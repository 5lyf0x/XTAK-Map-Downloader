"""Real r3/r4 launcher test with persistent missing tiles and selective retry."""
import io,json,pathlib,subprocess,sys,tempfile,threading,time,urllib.request,zipfile,sqlite3,hashlib
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
from PIL import Image
im=io.BytesIO();Image.new('RGB',(256,256),(40,80,120)).save(im,'PNG');tile=im.getvalue();calls=[];missing=set();phase=0;lock=threading.Lock();baseline_r4="--baseline-r4" in sys.argv
class TileServer(BaseHTTPRequestHandler):
 def do_GET(self):
  with lock:
   calls.append(self.path)
   if phase==0 and len(set(calls)) in (2,3):missing.add(self.path)
   fail=self.path in missing
  self.send_response(404 if fail else 200);self.end_headers()
  if not fail:self.wfile.write(tile)
 def log_message(self,*a):pass
srv=ThreadingHTTPServer(('127.0.0.1',0),TileServer);threading.Thread(target=srv.serve_forever,daemon=True).start()
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td);proc=None
 def launch(exe):
  global proc,base,token
  proc=subprocess.Popen([exe,'--data',str(p/'profile'),'--no-browser'],stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True);print(proc.stdout.readline().strip());base,token=proc.stdout.readline().strip().split('#')
 def call(route,data=None):
  r=urllib.request.Request(base+'api/'+route,data=None if data is None else json.dumps(data).encode(),headers={'X-XTAK-Token':token,'Content-Type':'application/json'});return json.load(urllib.request.urlopen(r,timeout=15))
 def wait(fn):
  for _ in range(500):
   v=call('state')
   if fn(v):return v
   time.sleep(.05)
  raise AssertionError(v)
 def stop():call('quit',{});proc.wait(timeout=12);assert proc.returncode==0
 def sha(path):return hashlib.sha256(pathlib.Path(path).read_bytes()).hexdigest()
 try:
  launch(sys.argv[1]);call('settings',{'Library':str(p/'maps'),'AutoResume':False,'Dark':True});call('source',{'Source':{'name':'Local fixture','url':f'http://127.0.0.1:{srv.server_port}/{{z}}/{{x}}/{{y}}.png','minZoom':0,'maxZoom':24,'scheme':'xyz','format':'png','workers':1,'allowed':True}});call('custom',{'Name':'Fixture Region','Points':[[-120,30],[-115,30],[-115,35],[-120,35]]});rid=next(x['id'] for x in call('regions') if x['properties']['name']=='Fixture Region');sid=next(x['id'] for x in call('state')['state']['sources'] if x['name']=='Local fixture');call('queue',{'Regions':[rid],'Maps':[{'ID':sid,'Lo':8,'Hi':8}],'Mode':'normal'});j=wait(lambda v:any(j['status']=='Incomplete' for j in v['state']['jobs']))['state']['jobs'][0];assert j['missing']==2 and j['done']>0,j;stop();digest=sha(j['path']);phase=1;calls.clear()
  launch(sys.argv[2]);assert call('state')['state']['jobs'][0]==j;rows=call('failures?id='+j['id']);assert rows['total']==2 and all((x['attempts']>0 and x['lastFailure'] if baseline_r4 else x['attempts']==0 and not x['lastFailure']) and x['reason']=='HTTP 404' for x in rows['rows']);assert sha(j['path'])==digest and not calls
  t=rows['rows'][0];url=f"/{t['Z']}/{t['X']}/{t['Y']}.png";missing.remove(url);call('job',{'ID':j['id'],'Action':'retry-selected','Tiles':[{k:t[k] for k in ['Z','X','Y']}]});j2=wait(lambda v:v['state']['jobs'][0]['status']=='Incomplete' and v['state']['jobs'][0]['missing']==1)['state']['jobs'][0];assert calls==[url] and j2['done']==j['done']+1,calls
  t=call('failures?id='+j['id'])['rows'][0];before_attempts=t['attempts'];call('job',{'ID':j['id'],'Action':'retry-selected','Tiles':[{k:t[k] for k in ['Z','X','Y']}]});wait(lambda v: v['state']['jobs'][0]['status']=='Incomplete');row=call('failures?id='+j['id'])['rows'][0];assert row['attempts']==before_attempts+1 and row['lastFailure'];call('job',{'ID':j['id'],'Action':'accept-partial'});assert call('state')['state']['jobs'][0]['partialAccepted'];assert call('failures?id='+j['id'])['total']==1
  out=p/'partial.zip';call('export',{'IDs':[j['id']],'Path':str(out),'Mode':'zip'});wait(lambda v:not v['exporting'] and v['exportStatus'].startswith('Export complete'));withzip=zipfile.ZipFile(out);m=json.loads(withzip.read('XTAK-VEIL-MAPS/manifest.json'));assert m['regions'][0]['maps'][0]['status']=='partial';assert withzip.testzip() is None;stop();launch(sys.argv[2]);assert call('state')['state']['jobs'][0]['partialAccepted'] and call('failures?id='+j['id'])['total']==1;stop();print('PASS: actual baseline incomplete profile, unchanged database on inspect, selective recovery, new attempts, partial export and persisted acknowledgment')
 finally:
  if proc and proc.poll() is None:proc.terminate();proc.wait(timeout=12)
srv.shutdown()
