import soundfile as sf,numpy as np
from scipy.signal import butter,sosfiltfilt
x,sr=sf.read('cara.wav'); v,_=sf.read('sep/vox_bs.wav'); N=len(x)
sos=butter(6,330,'high',fs=sr,output='sos'); lead=sosfiltfilt(sos,v,axis=0)
t=np.arange(N)/sr; g=np.zeros(N)
for a,b in ((48.80,98.9),(132.85,147.5)):
    g=np.maximum(g,np.clip(np.minimum((t-a)/.04,(b-t)/.4),0,1))
lead*=g[:,None]; sf.write('st/lead0.wav',lead,sr,subtype='FLOAT'); sf.write('st/rest0.wav',x-lead,sr,subtype='FLOAT')
