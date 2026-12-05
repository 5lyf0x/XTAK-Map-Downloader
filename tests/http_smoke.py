"""Exercise the actual launcher API with an isolated profile and mock provider."""
import io,json,pathlib,subprocess,sys,tempfile,threading,time,urllib.request,zipfile,sqlite3
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
from PIL import Image
im=io.BytesIO();Image.new('RGB',(256,256),(40,80,120)).save(im,'PNG');tile=im.getvalue()
class TileServer(BaseHTTPRequestHandler):
 def do_GET(self):
  self.send_response(200);self.send_header('Content-Type','image/png');self.end_headers();self.wfile.write(tile)
 def log_message(self,*a):pass
s=ThreadingHTTPServer(('127.0.0.1',0),TileServer);threading.Thread(target=s.serve_forever,daemon=True).start()
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td);proc=subprocess.Popen([sys.argv[1],'--data',str(p/'profile'),'--no-browser'],stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True)
 try:
  print(proc.stdout.readline().strip());u=proc.stdout.readline().strip();base,token=u.split('#');assert base.startswith('http://127.0.0.1:')
  def call(route,data=None):
   b=None if data is None else json.dumps(data).encode();r=urllib.request.Request(base+'api/'+route,data=b,headers={'X-XTAK-Token':token,'Content-Type':'application/json'});return json.load(urllib.request.urlopen(r,timeout=10))
  def wait(fn):
   for i in range(100):
    v=call('state');
    if fn(v):return v
    time.sleep(.1)
   raise AssertionError(v)
  assert len(call('regions'))==52;assert 'XTAK Offline Map Downloader' in urllib.request.urlopen(base).read().decode();call('settings',{'Library':str(p/'maps'),'AutoResume':True,'Dark':True});
  call('source',{'Source':{'name':'Local fixture','url':f'http://127.0.0.1:{s.server_port}/{{z}}/{{x}}/{{y}}.png','minZoom':0,'maxZoom':24,'scheme':'xyz','format':'png','workers':4,'allowed':True}})
  call('custom',{'Name':'Fixture Region','Points':[[-118.2,34.1],[-117.9,34.1],[-117.9,34.3],[-118.2,34.3]]})
  rid=next(x['id'] for x in call('regions') if x['properties']['name']=='Fixture Region');sid=next(x['id'] for x in call('state')['state']['sources'] if x['name']=='Local fixture')
  est=call('estimate',{'Regions':[rid],'Lo':8,'Hi':8,'KB':35});assert est['tiles']>0
  print(call('queue',{'Regions':[rid],'Maps':[{'ID':sid,'Lo':8,'Hi':8}],'Mode':'normal'}))
  st=wait(lambda v:any(j['status']=='Complete' for j in v['state']['jobs']));job=st['state']['jobs'][0];print('Download complete:',job['done'],'tiles');assert job['done']==est['tiles']
  with sqlite3.connect(job['path']) as db:assert db.execute('PRAGMA quick_check').fetchone()[0]=='ok'
  z=p/'maps.zip';call('export',{'IDs':[job['id']],'Path':str(z),'Mode':'zip','Partial':False,'Overwrite':False});wait(lambda v:v['exportStatus'].startswith('Export complete'));assert zipfile.ZipFile(z).testzip() is None
  call('export',{'IDs':[job['id']],'Path':str(p/'usb'),'Mode':'usb','Partial':False,'Overwrite':True});wait(lambda v:v['exportStatus'].startswith('Export complete'));assert len(list((p/'usb').rglob('*.mbtiles')))==1
  call('quit',{});proc.wait(timeout=12);assert proc.returncode==0;print('PASS: launcher HTTP API, actual tile acquisition, SQLite, ZIP and directory export, clean shutdown')
 finally:
  if proc.poll() is None:proc.terminate();proc.wait(timeout=10)
s.shutdown()
