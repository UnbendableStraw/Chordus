import soundfile as sf,numpy as np,json,os,shutil
from scipy.io import wavfile
sr=44100; x,_=sf.read('cara.wav'); N=len(x); t=np.arange(N)/sr
def ld(f,a):
    y,_=sf.read(f'st/{f}.wav'); o=np.zeros((N,2)); i=int(a*sr); m=min(len(y),N-i); o[i:i+m]=y[:m]; return o
def ramp(a,b): return np.clip((t-a)/(b-a),0,1)[:,None]
up1=ramp(48.62,48.74); up2=ramp(67.42,67.52); wA=1-up1; wB=up1*(1-up2); wC=up2
A={k:ld('A_'+k,0)*wA for k in ('t1','t2','t3','t4','ping','chord','chordtail')}
B={k:ld('B_'+k,48.3)*wB for k in ('t1','t3','t4','low')}
C={k:ld('C_'+k,67.0)*wC for k in ('t1','t3','t4','b1','b2','c1','c2','c3','c4','c5','c6')}
D={'drum':ld('C_drum',0)}
if True: D['drum_pre']=D['drum']*(1-wC)      # keep the split exact across the join
lead,_=sf.read('st/lead0.wav')
P={'lead':[lead],'t1':[A['t1'],B['t1'],C['t1']],'t2':[A['t2'],C['c3']],'t3':[A['t3'],B['t3'],C['t3']],'t4':[A['t4'],B['t4'],C['t4']],
 'ch1':[C['c1'],C['c2']],'ch2':[C['c4']],'ch3':[C['c5']],'ch4':[C['c6']],'ping':[A['ping']],
 'b1':[B['low'],C['b1']],'b2':[C['b2']],'drum':[D['drum']],'chord':[A['chord'],A['chordtail']]}
S={k:sum(v) for k,v in P.items()}
res=x-sum(S.values()); print('residual rms %.6f peak %.4f vs mix rms %.4f'%(res.std(),abs(res).max(),x.std()), 'where',[(round(float(t[i]),2)) for i in [abs(res).max(1).argmax()]])
S['chord'][:int(8*sr)]+=res[:int(8*sr)]; S['b1'][int(67*sr):]+=res[int(67*sr):]; S['t4'][int(8*sr):int(67*sr)]+=res[int(8*sr):int(67*sr)]
res=x-sum(S.values()); print('after assigning: residual rms %.2e'%res.std())
np.savez('st/final.npz',**{k:v.astype(np.float32) for k,v in S.items()})
# mono fold that follows each part's own stereo position and keeps its loudness
mono={}
for k,parts in P.items():
    m=np.zeros(N); st=S[k]
    # fold per section, positions differ between them
    for w in (wA,wB,wC):
        y=st*w; l,r=np.sqrt((y**2).mean(0))+1e-12; g=np.array([l,r])/np.hypot(l,r); f=y@g; e=np.sqrt((y**2).sum(1).mean()); q=f.std()
        if e<1e-6: continue
        m+=f*min(e/(q+1e-12),1.41)
    mono[k]=m
pk=max(abs(v).max() for v in mono.values()); print('peaks',{k:round(float(abs(v).max()/pk),3) for k,v in mono.items()})
out='/home/claude/chordus/dist/shows/Cara Mia Addio'; os.makedirs(out+'/stems',exist_ok=True)
rng=np.random.default_rng(0)
meta=[('lead','Prima Donna','Lead soprano, 0:49 to 1:38 and 2:13 to the end','voice',True,'#ff5a4a','01 Prima Donna'),
('t4','Turret 1: melody','The tune that opens the song, then the trills up high','voice',True,'#ffb347','02 Turret 1 melody'),
('t1','Turret 2: oom','The low downbeats, right side','voice',True,'#ffe066','03 Turret 2 oom'),
('t2','Turret 3: pah (right)','Answers on the off-beats until 0:42, then a middle choir line from 1:08','voice',True,'#9be564','04 Turret 3 pah right'),
('t3','Turret 4: pah (left)','Answers from the left side, then its own scooping line all the way through','voice',True,'#4ecdc4','05 Turret 4 pah left'),
('ch4','Choir: high','Joins at 1:08','voice',False,'#7fb7ff','06 Choir high'),
('ch3','Choir: upper','Joins at 1:08','voice',False,'#8f9bff','07 Choir upper'),
('ch2','Choir: middle','Joins at 1:08','voice',False,'#b58cff','08 Choir middle'),
('ch1','Choir: low','Joins at 1:08','voice',False,'#e58cf0','09 Choir low'),
('ping','Turret ping','The idle "ping" and deploy noise, 0:01 to 0:15','effect',False,'#ff8fa3','10 Turret ping'),
('b1','Contrabass','The deepest line, down to 39 Hz, from 1:07','bass',False,'#c98f5f','11 Contrabass'),
('b2','Cello bass','The bass line an octave up, from 1:08','bass',False,'#d9b38c','12 Cello bass'),
('drum','Big drum','From 1:17','bass',False,'#9aa3ad','13 Big drum'),
('chord','Opening chord','The hum before the singing starts, 0:00 to 0:12','bass',False,'#6d7f8f','14 Opening chord')]
tracks=[]
for id,name,desc,role,solo,col,fn in meta:
    y=mono[id]/pk*.89; q=np.where(abs(y)>1e-5,1,0); d=(rng.random(N)-rng.random(N))*q   # dither only where there is sound, so silence stays silent
    z=np.clip(np.round(y*32767+d),-32768,32767).astype(np.int16); wavfile.write(f'{out}/stems/{fn}.wav',sr,z)
    a=np.where(abs(z)>60)[0]; print(f"{name:18s} {a[0]/sr:6.1f}-{a[-1]/sr:6.1f}s rms {20*np.log10(y.std()+1e-9):6.1f} dB peak {20*np.log10(abs(y).max()):6.1f} dB")
    e=dict(id=id,name=name,desc=desc,file=f'stems/{fn}.wav',color=col,role=role,gainDb=0); 
    if solo: e['solo']=True
    tracks.append(e)
json.dump(dict(name='Cara Mia Addio',tracks=tracks,cast={}),open(out+'/show.json','w'),indent=2)
