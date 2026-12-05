"""Real r7 profile -> r8 merge of a downloaded map and USB fixture; no network during merge."""
import sys, tempfile, pathlib, subprocess, time, json, urllib.request, sqlite3, hashlib, threading, io, zipfile
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
from PIL import Image
buf=io.BytesIO();Image.new('RGB',(256,256),(33,77,88)).save(buf,'PNG');tile=buf.getvalue();buf=io.BytesIO();Image.new('RGB',(256,256),(123,45,67)).save(buf,'PNG');incoming_tile=buf.getvalue();calls=[]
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
  req=urllib.request.Request(base+'api/'+route,data=None if data is None else json.dumps(data).encode(),headers={'X-XTAK-Token':token,'Content-Type':'application/json'});return json.load(urllib.request.urlopen(req,timeout=20))
 def wait(f):
  for _ in range(300):
   v=call('state')
   if f(v):return v
   time.sleep(.05)
  raise AssertionError(v)
 def stop():
  call('quit',{});proc.wait(timeout=12);assert proc.returncode==0
 def sha(p):return hashlib.sha256(pathlib.Path(p).read_bytes()).hexdigest()
 def export(j,mode,path,partial=False):
  call('export',{'IDs':[j['id']],'Mode':mode,'Path':str(path),'Overwrite':True,'Partial':partial});return wait(lambda v:not v['exporting'] and v['exportStatus'].startswith('Export complete'))
 try:
  launch(sys.argv[1]);call('settings',{'Library':str(lib),'AutoResume':False,'Dark':False});call('source',{'Source':{'name':'Esri - Clarity fixture','url':f'http://127.0.0.1:{srv.server_port}/{{z}}/{{x}}/{{y}}.png','minZoom':0,'maxZoom':24,'scheme':'xyz','format':'png','workers':2,'allowed':True}});call('custom',{'Name':'Merge fixture','Points':[[-118.1,34.1],[-118.09999,34.1],[-118.09999,34.10001],[-118.1,34.10001]]});rid=next(x['id'] for x in call('regions') if x['properties']['name']=='Merge fixture');sid=next(x['id'] for x in call('state')['state']['sources'] if x['name']=='Esri - Clarity fixture');call('queue',{'Regions':[rid],'Maps':[{'ID':sid,'Lo':17,'Hi':17}],'Mode':'normal'});old=wait(lambda v:any(j['status']=='Complete' for j in v['state']['jobs']))['state'];j=old['jobs'][0];export(j,'usb',usb);original=sha(j['path']);stop();calls.clear()
  with sqlite3.connect(j['path']) as db: oldtiles=db.execute('select * from tiles').fetchall()
  # Independent XYZ database of the lower zooms, plus a differing overlap at Z17.
  incoming=root/'incoming.mbtiles'
  with sqlite3.connect(incoming) as db:
   db.executescript("create table metadata(name text primary key,value text);insert into metadata values('scheme','xyz'),('format','png');create table tiles(zoom_level integer,tile_column integer,tile_row integer,tile_data blob);create unique index tile_index on tiles(zoom_level,tile_column,tile_row);")
   for z in range(7,17):db.execute('insert into tiles values(?,?,?,?)',(z,1,2,incoming_tile))
   z,x,y,_=oldtiles[0];db.execute('insert into tiles values(?,?,?,?)',(z,x,(1<<z)-1-y,incoming_tile))
  usbhash=sha(incoming);launch(sys.argv[2]);assert call('state')['state']==old and sha(j['path'])==original;request={'Path':str(incoming),'Region':rid,'Name':j['source']['name'],'Scheme':'xyz','SourceID':sid};plan=call('import-plan',request);assert plan['canMerge'] and plan['registered'] and not plan['canReplace'],plan
  call('start-import',{**request,'Action':'merge','Confirm':True});v=wait(lambda v:not v['importing'] and v['importProgress']['phase']);assert v['importProgress']['phase']=='Complete',v;assert v['importProgress']['added']==10 and v['importProgress']['duplicates']==1,v;new=v['state']['jobs'][0];assert new['id']==j['id'] and new['path']==j['path'] and new['source']==j['source'] and new['actualMin']==7 and new['actualMax']==17 and new['lo']==17 and new['hi']==17;assert sha(incoming)==usbhash and not calls
  with sqlite3.connect(new['path']) as db:
   assert db.execute('select min(zoom_level),max(zoom_level),count(*) from tiles').fetchone()==(7,17,len(oldtiles)+10)
   for z,x,y,data in oldtiles:assert db.execute('select tile_data from tiles where zoom_level=? and tile_column=? and tile_row=?',(z,x,y)).fetchone()[0]==data
   for z in range(7,17):assert db.execute('select tile_data from tiles where zoom_level=? and tile_column=1 and tile_row=?',(z,(1<<z)-3)).fetchone()[0]==incoming_tile
  export(new,'usb',usb,True);assert len(list(usb.rglob('*.mbtiles')))==1 and sha(next(usb.rglob('*.mbtiles')))==sha(new['path']);export(new,'zip',root/'maps.zip',True);assert zipfile.ZipFile(root/'maps.zip').testzip() is None;stop();launch(sys.argv[2]);assert call('state')['state']['jobs'][0]==new;stop();print('PASS: actual r7 downloaded profile -> r8, original tiles and identities retained, XYZ lower zooms translated, overlap skipped, no provider requests, USB/ZIP export updated, restart preserved merged registration')
 finally:
  if proc and proc.poll() is None:proc.terminate();proc.wait(timeout=12)
srv.shutdown()
