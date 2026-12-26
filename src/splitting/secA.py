import soundfile as sf,numpy as np,time
from ntf import *
x,sr=sf.read('st/rest0.wav',stop=int(49.3*44100)); t0=time.time(); S=8.04;E=60
pings=[(.70,1.35),(1.78,2.6),(4.28,5.3),(6.48,7.5),(8.82,9.7),(11.52,12.4),(14.5,15.4)]
vs=[Voice('chord',list(range(33,100)),.5,on=[(0,8.06)],tilt=1.6,noise=[(60,400),(400,3000),(3000,18000)],wid=.9,drift=.002),
 Voice('chordtail',[33,45,52],.5,on=[(8.0,12.5)],tilt=3,wid=.8,drift=.001,floor=2e-4),
 Voice('ping',[],.9,on=pings,noise=[(1500,3500),(2500,11500),(1500,11500)]),
 Voice('t1',[58,60],.62,on=[(S,E)],tilt=1.3,noise=[(40,180)]), Voice('t2',[62,63],.85,on=[(S,E)],tilt=1.3),
 Voice('t3',[63.7,64.3,65,66,67,68],.15,lock=.6,on=[(S,E)],tilt=1.3,wid=1.3), Voice('t4',list(range(69,79)),.5,on=[(S,E)],tilt=1.3,floor=2e-4)]
o,a=separate(x,vs,n=4096,h=1024,iters=120); print(time.time()-t0)
for k,y in o.items(): sf.write(f'st/A_{k}.wav',y,sr,subtype='FLOAT'); print(k,'rms',[round(float(y[int(p*sr):int((p+5)*sr)].std()),4) for p in range(0,49,5)])
print('sum err',np.abs(sum(o.values())-x).max())
