"""Verify exact r10 profile continuity and r11 capacity API over actual HTTP."""
import json, pathlib, subprocess, sys, tempfile, urllib.request, urllib.error, time, hashlib, sqlite3
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import threading,io
from PIL import Image
b=io.BytesIO();Image.new('RGB',(256,256),(30,75,110)).save(b,'PNG');tile=b.getvalue()
class Provider(BaseHTTPRequestHandler):
 def do_GET(self):
  self.send_response(200);self.send_header('Content-Type','image/png');self.end_headers();self.wfile.write(tile)
 def log_message(self,*a):pass
srv=ThreadingHTTPServer(('127.0.0.1',0),Provider);threading.Thread(target=srv.serve_forever,daemon=True).start()
with tempfile.TemporaryDirectory() as td:
 root=pathlib.Path(td);proc=None
 def launch(exe):
  global proc,base,token
  proc=subprocess.Popen([exe,'--data',str(root/'profile'),'--no-browser'],stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True)
  print(proc.stdout.readline().strip());base,token=proc.stdout.readline().strip().split('#')
 def call(path,data=None):
  req=urllib.request.Request(base+'api/'+path,data=None if data is None else json.dumps(data).encode(),headers={'X-XTAK-Token':token,'Content-Type':'application/json'});return json.load(urllib.request.urlopen(req,timeout=15))
 def stop():
  global proc
  call('quit',{});proc.wait(timeout=12);assert proc.returncode==0;proc=None
 try:
  launch(sys.argv[1]);call('settings',{'Library':str(root/'maps'),'AutoResume':True,'Dark':True});call('source',{'Source':{'name':'Fixture map','url':f'http://127.0.0.1:{srv.server_port}/{{z}}/{{x}}/{{y}}.png','minZoom':0,'maxZoom':24,'scheme':'xyz','format':'png','workers':2,'allowed':True}});call('custom',{'Name':'Fixture Region','Points':[[-118.2,34.1],[-117.9,34.1],[-117.9,34.3],[-118.2,34.3]]});rid=next(x['id'] for x in call('regions') if x['properties']['name']=='Fixture Region');sid=next(x['id'] for x in call('state')['state']['sources'] if x['name']=='Fixture map');call('queue',{'Regions':[rid],'Maps':[{'ID':sid,'Lo':8,'Hi':8}],'Mode':'normal'});
  for i in range(150):
   st=call('state')['state']
   if st['jobs'] and st['jobs'][0]['status']=='Complete':break
   time.sleep(.1)
  else:raise AssertionError(st)
  stop();state0=json.loads((root/'profile'/'state.json').read_text());job=state0['jobs'][0];mapfile=pathlib.Path(job['path']);original=hashlib.sha256(mapfile.read_bytes()).hexdigest();launch(sys.argv[2]);assert call('state')['state']==state0;assert hashlib.sha256(mapfile.read_bytes()).hexdigest()==original
  # Query the configured working volume; normal map polling excludes capacity.
  cap=call('library-capacity');assert cap['path']==state0['library'] and cap['capacity']['total']>0,cap
  import os
  fs=os.statvfs(state0['library']);assert cap['capacity']['total']==fs.f_blocks*fs.f_frsize
  assert call('storage?capacity=0')['capacity'] is None
  assert call('storage')['capacity']['total']==cap['capacity']['total']
  lib=pathlib.Path(state0['library']);missing=lib.with_name('temporarily-disconnected');lib.rename(missing)
  try:
   assert call('library-capacity')['capacity'] is None
   assert call('state')['libraryError']
  finally:missing.rename(lib)
  assert call('library-capacity')['capacity']['total']==cap['capacity']['total']
  for style in ['midnight','tactical','cyan','atlas','amber','status','relief','blueprint','heatmap','markers']:
   call('map-style',{'Style':style});assert call('state')['state']['mapStyle']==style
  try:call('map-style',{'Style':'invalid'});raise AssertionError('invalid style accepted')
  except urllib.error.HTTPError:pass
  assert call('state')['state']['mapStyle']=='markers';stop();launch(sys.argv[2]);st=call('state')['state'];assert st.pop('mapStyle')=='markers';assert st==state0;assert hashlib.sha256(mapfile.read_bytes()).hexdigest()==original;stop();print('PASS: actual r10 profile/job/source/path preserved, capacity API scoped to library and missing drive handled, 10 settings accepted, invalid rejected, persisted after restart, original map SHA unchanged')
 finally:
  if proc is not None and proc.poll() is None:proc.terminate();proc.wait(timeout=10)
srv.shutdown()
