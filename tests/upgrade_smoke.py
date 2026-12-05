"""Create real baseline state and tiles; launch next revision with same profile and extend coverage."""
import sys, tempfile, pathlib, subprocess, time, json, urllib.request, sqlite3, hashlib, threading, io, zipfile
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from PIL import Image
buf=io.BytesIO();Image.new('RGB',(256,256),(33,77,88)).save(buf,'PNG');tile=buf.getvalue();calls=[]
class Server(BaseHTTPRequestHandler):
 def do_GET(self):
  calls.append(self.path);self.send_response(200);self.send_header('Content-Type','image/png');self.end_headers();self.wfile.write(tile)
 def log_message(self,*a):pass
srv=ThreadingHTTPServer(('127.0.0.1',0),Server);threading.Thread(target=srv.serve_forever,daemon=True).start()
with tempfile.TemporaryDirectory() as temp:
 root=pathlib.Path(temp);profile=root/'profile';lib=root/'library';usb=root/'usb';proc=None
 def launch(exe):
  global proc,base,token
  proc=subprocess.Popen([exe,'--data',str(profile),'--no-browser'],stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True);print(proc.stdout.readline().strip());base,token=proc.stdout.readline().strip().split('#')
 def call(route,data=None):
  req=urllib.request.Request(base+'api/'+route,data=None if data is None else json.dumps(data).encode(),headers={'X-XTAK-Token':token,'Content-Type':'application/json'});return json.load(urllib.request.urlopen(req,timeout=10))
 def wait(f):
  for _ in range(300):
   v=call('state')
   if f(v):return v
   time.sleep(.05)
  raise AssertionError(v)
 def stop():
  call('quit',{});proc.wait(timeout=12);assert proc.returncode==0
 def sha(p):return hashlib.sha256(pathlib.Path(p).read_bytes()).hexdigest()
 def export(j,mode,path):
  call('export',{'IDs':[j['id']],'Mode':mode,'Path':str(path),'Overwrite':True});return wait(lambda v:not v['exporting'] and v['exportStatus'].startswith('Export complete'))
 try:
  launch(sys.argv[1]);call('settings',{'Library':str(lib),'AutoResume':False,'Dark':False});call('source',{'Source':{'name':'Continuity map','url':f'http://127.0.0.1:{srv.server_port}/{{z}}/{{x}}/{{y}}.png','minZoom':0,'maxZoom':24,'scheme':'xyz','format':'png','workers':2,'allowed':True}});call('custom',{'Name':'Continuity region','Points':[[-118.2,34.1],[-117.9,34.1],[-117.9,34.3],[-118.2,34.3]]});rid=next(x['id'] for x in call('regions') if x['properties']['name']=='Continuity region');sid=next(x['id'] for x in call('state')['state']['sources'] if x['name']=='Continuity map');call('queue',{'Regions':[rid],'Maps':[{'ID':sid,'Lo':8,'Hi':8}],'Mode':'normal'});old=wait(lambda v:any(j['status']=='Complete' for j in v['state']['jobs']))['state'];j=old['jobs'][0];export(j,'usb',usb);original=sha(j['path']);stop();calls.clear()
  launch(sys.argv[2]);new=call('state')['state'];assert new==old,(new,old);assert sha(j['path'])==original;assert not calls;storage=call('storage');assert storage['maps'][j['id']]['bytes']==pathlib.Path(j['path']).stat().st_size and storage['bytes']==pathlib.Path(j['path']).stat().st_size and storage['unknown']==0 and storage['capacity']['total']>0;space=call('export-space',{'IDs':[j['id']],'Path':str(usb),'Mode':'usb'});assert space['selected']==storage['bytes'] and space['required']>space['selected'] and not space.get('error'),space;print('PASS: exact baseline persisted settings, source, custom region, job ID/path, tile database hash and no download on startup')
  call('queue',{'Regions':[rid],'Maps':[{'ID':sid,'Lo':8,'Hi':9}],'Mode':'normal'});j2=wait(lambda v:any(j['status']=='Complete' and j['hi']==9 for j in v['state']['jobs']))['state']['jobs'][0];assert j2['id']==j['id'] and j2['path']==j['path'];assert calls and all(x.startswith('/9/') for x in calls),calls
  with sqlite3.connect(j2['path']) as db:assert db.execute('select min(zoom_level),max(zoom_level) from tiles').fetchone()==(8,9)
  for mode,path in [('usb',usb),('zip',root/'maps.zip')]:
   v=export(j2,mode,path);p=v['exportProgress'];assert p['phase']=='Complete' and p['prepared']==p['copied']==p['verified']==p['total'] and not p['canCancel'],p
  assert sha(next(usb.rglob('*.mbtiles')))==sha(j2['path']);assert zipfile.ZipFile(root/'maps.zip').testzip() is None;print('PASS: next revision extends baseline map in place, no old tile requests, replaces baseline USB map, reports exact progress for both export types');stop()
 finally:
  if proc and proc.poll() is None:proc.terminate();proc.wait(timeout=12)
srv.shutdown()
