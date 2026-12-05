"""Real r5 import -> r6 upgrade, explicit region/source association and USB update."""
import sys,tempfile,pathlib,subprocess,time,json,urllib.request,urllib.error,sqlite3,hashlib,threading,io,zipfile
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
from PIL import Image
buf=io.BytesIO();Image.new('RGB',(256,256),(40,70,100)).save(buf,'PNG');tile=buf.getvalue();buf=io.BytesIO();Image.new('RGB',(256,256),(200,10,10)).save(buf,'PNG');original_tile=buf.getvalue();calls=[]
class Server(BaseHTTPRequestHandler):
 def do_GET(self):
  calls.append(self.path);self.send_response(200);self.end_headers();self.wfile.write(tile)
 def log_message(self,*a):pass
srv=ThreadingHTTPServer(('127.0.0.1',0),Server);threading.Thread(target=srv.serve_forever,daemon=True).start()
with tempfile.TemporaryDirectory() as tmp:
 root=pathlib.Path(tmp);profile=root/'profile';lib=root/'library';usb=root/'usb';proc=None;inputfile=root/'original.mbtiles'
 with sqlite3.connect(inputfile) as d:
  d.executescript("create table metadata(name text,value text);create table tiles(zoom_level integer,tile_column integer,tile_row integer,tile_data blob);create unique index coord on tiles(zoom_level,tile_column,tile_row);insert into metadata values('format','png'),('scheme','xyz'),('bounds','-119,33,-117,35');create table xtak_state(k text primary key,v text);insert into xtak_state values('scanned','yes');")
  d.execute('insert into tiles values(8,44,102,?)',(original_tile,))
 def launch(exe):
  global proc,base,token
  proc=subprocess.Popen([exe,'--data',str(profile),'--no-browser'],stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True);print(proc.stdout.readline().strip());base,token=proc.stdout.readline().strip().split('#')
 def call(route,data=None):
  req=urllib.request.Request(base+'api/'+route,data=None if data is None else json.dumps(data).encode(),headers={'X-XTAK-Token':token,'Content-Type':'application/json'});return json.load(urllib.request.urlopen(req,timeout=20))
 def wait(f):
  for _ in range(400):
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
  launch(sys.argv[1]);call('settings',{'Library':str(lib),'AutoResume':False,'Dark':True});call('source',{'Source':{'name':'Esri - Clarity','url':f'http://127.0.0.1:{srv.server_port}/{{z}}/{{x}}/{{y}}.png','minZoom':0,'maxZoom':24,'scheme':'xyz','format':'png','workers':2,'allowed':True}});call('custom',{'Name':'Southern California fixture','Points':[[-118.2,34.1],[-117.9,34.1],[-117.9,34.3],[-118.2,34.3]]});rid=next(x['id'] for x in call('regions') if x['properties']['name']=='Southern California fixture');sid=next(x['id'] for x in call('state')['state']['sources'] if x['name']=='Esri - Clarity');call('import-map',{'Path':str(inputfile),'Region':rid,'Name':'Esri - Clarity','Scheme':'xyz'});old=call('state')['state'];j=old['jobs'][0];export(j,'usb',usb);before=sha(j['path']);r=call('queue',{'Regions':[rid],'Maps':[{'ID':sid,'Lo':8,'Hi':9}],'Mode':'normal'});assert 'name collision' in r['results'][0];stop()
  launch(sys.argv[2]);assert call('state')['state']==old;assert sha(j['path'])==before;assert not calls
  r=call('queue',{'Regions':[rid],'Maps':[{'ID':sid,'Lo':8,'Hi':9}],'Mode':'normal'});assert 'Extend Zoom' in r['results'][0];assert sha(j['path'])==before
  try:call('extend-map',{'ID':j['id'],'SourceID':sid,'Lo':8,'Hi':9,'Confirm':False});raise AssertionError('unconfirmed association accepted')
  except urllib.error.HTTPError as e:assert e.code==400
  r=call('queue',{'Regions':[rid],'Maps':[{'ID':sid,'Lo':8,'Hi':9}],'Mode':'normal','LinkImports':{rid+':'+sid:j['id']}});assert r['results'][0].startswith('Queued:'),r
  state=wait(lambda v:v['state']['jobs'][0]['status'] in ['Complete','Failed']);j2=state['state']['jobs'][0];assert j2['status']=='Complete',j2;assert len(state['state']['jobs'])==1 and j2['id']==j['id'] and j2['path']==j['path'] and j2['source']==j['source'] and j2['downloadSourceId']==sid;assert calls and '/8/44/102.png' not in calls,calls
  with sqlite3.connect(j2['path']) as d:assert d.execute('select tile_data from tiles where zoom_level=8 and tile_column=44 and tile_row=102').fetchone()[0]==original_tile;assert d.execute('select min(zoom_level),max(zoom_level) from tiles').fetchone()==(8,9);assert d.execute("select value from metadata where name='scheme'").fetchone()[0]=='xyz'
  export(j2,'usb',usb);assert len(list(usb.rglob('*.mbtiles')))==1;assert sha(next(usb.rglob('*.mbtiles')))==sha(j2['path']);export(j2,'zip',root/'maps.zip');assert zipfile.ZipFile(root/'maps.zip').testzip() is None;stop();launch(sys.argv[2]);assert call('state')['state']['jobs'][0]['downloadSourceId']==sid;stop();print('PASS: actual r5 collision, unchanged r5 import upgrade, confirmed source linking from Regions, XYZ preservation, USB replacement, ZIP export, persisted association')
 finally:
  if proc and proc.poll() is None:proc.terminate();proc.wait(timeout=12)
srv.shutdown()
