import soundfile as sf,numpy as np,time,sys
from ntf import *
sr=44100;a0=48.3; x,_=sf.read('st/rest0.wav',start=int(a0*sr),stop=int(68.3*sr)); t0=time.time()
def V(name,p,a,b,**k): return Voice(name,p,on=[(a-a0,b-a0)],**k)
R=[(58,48.85,50.15),(57,50.05,51.25),(55,51.2,53.6),(51,53.45,56.0),(53,55.9,57.2),(57,57.1,58.4),(58,58.3,60.7),(57,60.6,61.8),(53,61.7,63.05),(55,63.0,64.2),(58,64.15,65.35),(51,65.25,66.6),(53,66.5,67.9)]
L=[([65],48.8,51.3),([62],51.2,53.7),([63],53.55,56.1),([60],55.9,58.45),([62],58.3,60.75),([60],60.6,63.1),([58],62.95,63.5),([63],63.35,65.5),([67],63.7,64.45),([58],64.5,65.1),([65],65.3,67.9)]
vs=[]
for p,a,b in R:
    vs.append(V('t1',[p],a,b,pan=.6,lock=0,tilt=1.3))
    vs.append(V('t1',[p-4,p-3,p-2],a-.05,a+.55,pan=.97,lock=1,tilt=2.2,wid=1.3,floor=1e-4,hmax=2))
for p,a,b in L:
    vs.append(V('t3',p,a,b,pan=.4,lock=0,tilt=1.2,wid=1.0))
    vs.append(V('t3',[p[0]-4,p[0]-3,p[0]-2,p[0]-1],a,b,pan=.04,lock=1,tilt=1.6,wid=1.2,floor=1e-4,hmax=5))
vs+= [V('t1',[],48.3,67.4,pan=.6,noise=[(30,190)]),V('t4',[80,81,82,83],58.25,63.4,pan=.55,tilt=1.3,wid=1.1,drift=.01),V('t4',[78,79,80],63.2,65.9,pan=.55,tilt=1.3,wid=1.1,drift=.01),V('t4',[76,77,78],65.85,67.9,pan=.65,tilt=1.3,wid=1.1,drift=.01),
 V('low',list(range(27,49)),67.4,70,pan=.5,tilt=1.5)]
o,a=separate(x,vs,n=4096,h=1024,iters=120); print(time.time()-t0)
for k,y in o.items(): sf.write(f'st/B_{k}.wav',y,sr,subtype='FLOAT'); print(k,round(float(y.std()),4))
