"""Score- and pan-informed stereo NTF. Every template is a strict harmonic comb (only the strength of its
own partials is learned), owned by one voice. Wiener masks from the fitted model split the mix and add up to it."""
import numpy as np, torch
torch.set_num_threads(2); SR=44100
def stft(x,n,h): return torch.stft(torch.tensor(x.T.copy(),dtype=torch.float32),n,h,window=torch.hann_window(n),return_complex=True,center=True)
def istft(X,n,h,N): return torch.istft(X,n,h,window=torch.hann_window(n),center=True,length=N).numpy().T
class Voice:
    """pitches: midi notes. on: time spans. pan 0=left 1=right. lock: how firmly the pan is held."""
    def __init__(s,name,pitches,pan=.5,tilt=1.2,wid=1.0,drift=.004,floor=1e-3,on=None,noise=None,lock=0.,hmax=50,gain=1.):
        s.__dict__.update(locals())
def separate(x,voices,n=4096,h=1024,iters=120,fmax=11000,sharp=1.7,seed=0,verbose=True):
    N=len(x); X=stft(x,n,h); C,Fa,T=X.shape; F=min(Fa,int(fmax*n/SR)); V=X.abs()[:,:F]+1e-7
    t=np.arange(T)*h/SR; fr=np.arange(F)*SR/n; bw=SR/n; HM=48
    LB=[];A=[];FL=[];G=[];own=[];lab=[];gate=[];lock=[]
    for vi,v in enumerate(voices):
        g=np.ones(T) if v.on is None else np.zeros(T)
        for a,b in (v.on or []): g=np.maximum(g,np.clip(np.minimum((t-a)/.03+1,(b-t)/.03+1),0,1))
        for p in list(v.pitches)+[tuple(q) for q in (v.noise or [])]:
            L=np.zeros((HM,F),np.float32); a=np.zeros(HM,np.float32)
            if isinstance(p,tuple):
                lo,hi=p; w=1/(1+np.exp(-(fr-lo)/(lo*.12+1)))/(1+np.exp((fr-hi)/(hi*.12+1))); L[0]=w/w.sum(); a[0]=1; fl=np.zeros(F)
            else:
                f0=440*2**((p-69)/12)
                for k in range(1,min(HM,v.hmax)+1):
                    if f0*k>fmax: break
                    w=np.exp(-.5*((fr-f0*k)/bw/(v.wid+v.drift*f0*k/bw))**2); L[k-1]=w/(w.sum()+1e-9); a[k-1]=k**-v.tilt
                a/=a.sum(); fl=v.floor/(1+(fr/(3*f0))**2)*(fr>f0*.45)
            LB.append(L);A.append(a);FL.append(fl);own.append(vi);lab.append(p);gate.append(g);G.append((2*(1-v.pan),2*v.pan));lock.append(v.lock)
    LB=torch.tensor(np.array(LB)); A=torch.tensor(np.array(A)); FL=torch.tensor(np.array(FL),dtype=torch.float32); A0=A.clone()
    G=torch.tensor(np.array(G).T,dtype=torch.float32); G0=G.clone(); lock=torch.tensor(lock,dtype=torch.float32); gate=torch.tensor(np.array(gate),dtype=torch.float32)
    K=len(own); mk=lambda: (torch.einsum('khf,kh->kf',LB,A)+FL).T
    W=mk(); torch.manual_seed(seed); H=(V.sum((0,1))[None]/K*(.5+torch.rand(K,T)))*gate
    mod=lambda: torch.stack([(W*G[c])@H for c in range(C)])+1e-9
    for it in range(iters):
        R=V/mod(); H=H*(sum((W*G[c]).T@R[c] for c in range(C)))/(sum((W*G[c]).sum(0) for c in range(C))[:,None]+1e-9)*gate
        if it>6 and it%2==0:
            R=V/mod(); num=sum(R[c]@H.T*G[c] for c in range(C)); den=(H.sum(1)*G.sum(0))
            up=torch.einsum('khf,fk->kh',LB,num)/(den[:,None]+1e-9); A=A*up; A=A/(A.sum(1,keepdim=True)+1e-9); A=.93*A+.07*A0; W=mk()
            R=V/mod(); G=G*torch.stack([((R[c].T@W)*H.T).sum(0) for c in range(C)])/(H.sum(1)*W.sum(0)+1e-9)
            s=G.sum(0)/2+1e-9; G=G/s; H=H*s[:,None]; G=(1-lock)*G+lock*G0
    if verbose: M=mod(); print('KL/energy %.3f'%float((V*torch.log(V/M)-V+M).sum()/V.sum()))
    names=[]; [names.append(v.name) for v in voices if v.name not in names]; own=np.array(own); parts={}
    for nm in names:
        k=torch.tensor([i for i in range(K) if voices[own[i]].name==nm]); g=voices[own[int(k[0])]].gain
        parts[nm]=(torch.stack([(W[:,k]*G[c,k])@H[k] for c in range(C)])*g)**sharp
    tot=sum(parts.values())+1e-14; out={}
    for nm in names:
        m=parts[nm]/tot; top=m[:,-40:].mean(1,keepdim=True).expand(-1,Fa-F,-1); out[nm]=istft(X*torch.cat([m,top],1),n,h,N)
    return out,dict(H=H.numpy(),own=own,lab=lab,G=G.numpy(),t=t,names=[voices[i].name for i in own])
