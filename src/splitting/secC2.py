import soundfile as sf,numpy as np,time,pickle
from ntf import *
sr=44100;a0=67.0; x,_=sf.read('st/restC.wav'); a=pickle.load(open('C1.pkl','rb')); T=a['H'].shape[1]; dt=2048/sr
def act(v):
    k=[j for j,nm in enumerate(a['names']) if nm==v]; k.sort(key=lambda j:a['lab'][j]); return [a['lab'][j] for j in k],a['H'][k]
def viterbi(P,E,sil,sw):   # E: evidence (pitch,time); extra silence state
    E=np.vstack([E,np.full(E.shape[1],sil)]); L=np.log(E+1e-3*E.max()); K=len(L); D=L[:,0].copy(); B=np.zeros((K,E.shape[1]),int)
    for t in range(1,E.shape[1]):
        j=D.argmax(); stay=D; go=D[j]-sw; B[:,t]=np.where(stay>=go,np.arange(K),j); D=np.maximum(stay,go)+L[:,t]
    p=[D.argmax()]
    for t in range(E.shape[1]-1,0,-1): p.append(B[p[-1],t])
    return np.array([P[i] if i<len(P) else 0 for i in p[::-1]])
def spans(path):
    out={}; s=0
    for i in range(1,len(path)+1):
        if i==len(path) or path[i]!=path[s]:
            if path[s]: out.setdefault(int(path[s]),[]).append((s*dt-.05,i*dt+.07))
            s=i
    return out
def smooth(H,n=5): k=np.hanning(n+2); k/=k.sum(); return np.array([np.convolve(h,k,'same') for h in H])
P3,H3=act('t3'); i=[k for k,p in enumerate(P3) if p>=57]; P3=[P3[k] for k in i]; E3=smooth(H3[i]); pk=np.percentile(E3.max(0),70); s3=viterbi(P3,E3,pk*.10,2.5)
Pb,Hb=act('b1'); Eb=smooth(Hb,9); sb=viterbi(Pb,Eb,np.percentile(Eb.max(0),70)*.08,5)
octave={10:58,9:57,7:55,8:56,3:51,5:53,4:52,6:54}   # where this turret sang each bass note in the previous section
s1=np.array([octave.get(int(p)%12,0) if p else 0 for p in sb]); s1[:np.searchsorted(np.arange(T)*dt+a0,67.6)]=0
P4,H4=act('t4'); E4=smooth(H4,7); thr=np.percentile(E4.max(0),75)*.28; on4=E4>thr
tt=np.arange(T)*dt+a0; end=np.searchsorted(tt,143.4); s3[end:]=0; s1[end:]=0; on4[:,np.searchsorted(tt,144):]=False
import librosa
def show(s): 
    o=[];q=0
    for i in range(1,len(s)+1):
        if i==len(s) or s[i]!=s[q]: o.append(f"{tt[q]:.1f}:{librosa.midi_to_note(s[q],unicode=False) if s[q] else '-'}"); q=i
    return ' '.join(o)
print('T3',show(s3)); print('T1',show(s1))
vs=[]
f4=spans(np.where(s3==65,65,0)).get(65,[])
for p,on in spans(s3).items():
    free=p==65
    vs.append(Voice('t3',[p],on=on,pan=.42 if free else .14,lock=0 if free else .75))
    vs.append(Voice('t3',[q for q in range(p-4,p) if q>=53],on=on,pan=.04,lock=1,tilt=1.6,wid=1.2,floor=1e-4,hmax=6))
for p,on in spans(s1).items():
    vs.append(Voice('t1',[p],on=on,pan=.85,lock=.8)); vs.append(Voice('t1',[p-3,p-2],on=on,pan=.97,lock=1,tilt=2.2,floor=1e-4,hmax=2))
for j,p in enumerate(P4):
    on=[]; m=on4[j].copy()
    for nb in (j-1,j+1):
        if 0<=nb<len(P4): m|=on4[nb]&(E4[j]>thr*.5)
    s=0
    for i in range(1,T+1):
        if i==T or m[i]!=m[s]:
            if m[s] and (i-s)*dt>.15: on.append((s*dt-.05,i*dt+.05))
            s=i
    if on: vs.append(Voice('t4',[p],on=on,pan=.76,lock=.8,drift=.01))
notf4=[]; c=0.
for q0,q1 in sorted(f4): notf4.append((c,q0)); c=q1
notf4.append((c,999))
vs+=[Voice('b1',range(26,39),lock=.3,tilt=1.8,hmax=8),Voice('b2',range(39,50),lock=.3,tilt=1.6,hmax=20),
 Voice('c1',range(50,57),lock=.5),Voice('c2',range(57,61),lock=.5),Voice('c3',[61,62,63,64,66],lock=.5),Voice('c3',[65],on=notf4,lock=.5),Voice('c4',range(67,72),lock=.5),Voice('c5',range(72,77),lock=.5),Voice('c6',range(77,85),lock=.5)]
t0=time.time(); o,b=separate(x,vs,n=6144,h=1024,iters=110); print(time.time()-t0)
for k,y in o.items(): sf.write(f'st/C_{k}.wav',y,sr,subtype='FLOAT')
print({k:[round(float(y[int(p*sr):int((p+8)*sr)].std()),4) for p in range(0,88,8)] for k,y in o.items()}); print('sum err',abs(sum(o.values())-x)[4096:-4096].max())
