import soundfile as sf,numpy as np,time,pickle
from ntf import *
import matplotlib; matplotlib.use('Agg'); import matplotlib.pyplot as plt
sr=44100;a0=67.0
r,_=sf.read('st/rest0.wav'); d,_=sf.read('sep/dm/htdemucs_ft/cara/drums.wav'); N=len(r); d=d[:N]; t=np.arange(N)/sr
g=np.clip((t-76.6)/.3,0,1)*np.clip((149-t)/3,0,1); drum=d*g[:,None]; sf.write('st/C_drum.wav',drum,sr,subtype='FLOAT')
x=(r-drum)[int(a0*sr):]; sf.write('st/restC.wav',x,sr,subtype='FLOAT'); t0=time.time()
vs=[Voice('b1',range(26,39),lock=.3,tilt=1.8,hmax=8),Voice('b2',range(39,49),lock=.3,tilt=1.6,hmax=20),
 Voice('c1',range(50,57),lock=.7),Voice('c2',range(57,61),lock=.7),Voice('c3',range(61,67),lock=.7),Voice('c4',range(67,72),lock=.7),Voice('c5',range(72,77),lock=.7),Voice('c6',range(77,84),lock=.7),
 Voice('t1',range(45,60),pan=.96,lock=1),Voice('t3',range(53,68),pan=.10,lock=1),Voice('t4',range(72,85),pan=.78,lock=.9,drift=.01),
 Voice('n',[],noise=[(100,600),(500,3000),(2500,12000)])]
o,a=separate(x,vs,n=8192,h=2048,iters=80); print(time.time()-t0)
pickle.dump(a,open('C1.pkl','wb'))
fig,ax=plt.subplots(5,1,figsize=(28,22),sharex=True)
for i,v in enumerate(['t1','t3','t4','c','b']):
    k=[j for j,nm in enumerate(a['names']) if (nm==v if v!='c' and v!='b' else nm.startswith(v)) and not isinstance(a['lab'][j],tuple)]
    k=sorted(k,key=lambda j:a['lab'][j]); H=a['H'][k]; 
    ax[i].imshow((H/np.percentile(H,99.7)).clip(0,1)**.6,origin='lower',aspect='auto',extent=[a0,a0+a['t'][-1],0,len(k)],cmap='magma'); 
    import librosa; ax[i].set_yticks(np.arange(len(k))+.5); ax[i].set_yticklabels([librosa.midi_to_note(a['lab'][j],unicode=False) for j in k],fontsize=7); ax[i].set_title(v); ax[i].set_xticks(range(67,156,2)); ax[i].grid(alpha=.15)
plt.tight_layout(); plt.savefig('C1.png',dpi=62)
