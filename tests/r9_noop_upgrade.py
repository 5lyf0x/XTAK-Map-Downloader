"""Measure r8/r9 on the same registered map, Linux host only; no provider calls."""
import hashlib, io, json, pathlib, sqlite3, subprocess, sys, tempfile, time, urllib.request
from PIL import Image
buf=io.BytesIO();Image.new('RGB',(256,256),(33,77,88)).save(buf,'PNG');image=buf.getvalue();payload=image+b'\0'*max(0,4096-len(image));other=image+b'\1'*max(0,4096-len(image))

def sha(p):
 with open(p,'rb') as f:return hashlib.file_digest(f,'sha256').hexdigest()

def fixture(p,tiles,img):
 with sqlite3.connect(p) as d:
  d.executescript("CREATE TABLE metadata(name TEXT PRIMARY KEY,value TEXT);INSERT INTO metadata VALUES('scheme','tms'),('format','png');CREATE TABLE tiles(zoom_level INTEGER,tile_column INTEGER,tile_row INTEGER,tile_data BLOB);CREATE UNIQUE INDEX tile_index ON tiles(zoom_level,tile_column,tile_row);")
  d.executemany('INSERT INTO tiles VALUES(?,?,?,?)',((z,x,y,img) for z,x,y in tiles))

with tempfile.TemporaryDirectory() as tmp:
 root=pathlib.Path(tmp);profile=root/'profile';library=root/'library';src=root/'source.mbtiles';incoming=root/'incoming.mbtiles';proc=None
 fixture(src,[(5,1,2)]+[(17,x,42) for x in range(20000)],payload)
 fixture(incoming,[(17,x,42) for x in range(5000)],other)
 def launch(exe):
  global proc,base,token
  proc=subprocess.Popen([exe,'--data',str(profile),'--no-browser'],stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True);print(proc.stdout.readline().strip(),flush=True);base,token=proc.stdout.readline().strip().split('#')
 def call(route,data=None):
  req=urllib.request.Request(base+'api/'+route,data=None if data is None else json.dumps(data).encode(),headers={'X-XTAK-Token':token,'Content-Type':'application/json'});return json.load(urllib.request.urlopen(req,timeout=90))
 def wait(predicate):
  for _ in range(3000):
   v=call('state')
   if predicate(v):return v
   time.sleep(.01)
  raise AssertionError(v)
 def stop():
  call('quit',{});proc.wait(timeout=12);assert proc.returncode==0
 try:
  launch(sys.argv[1]);call('settings',{'Library':str(library),'AutoResume':False,'Dark':True});call('custom',{'Name':'Comparison fixture','Points':[[-118.1,34.1],[-118.09999,34.1],[-118.09999,34.10001],[-118.1,34.10001]]});rid=next(r['id'] for r in call('regions') if r['properties']['name']=='Comparison fixture');call('import-map',{'Path':str(src),'Region':rid,'Name':'Clarity','Scheme':'tms'});j=call('state')['state']['jobs'][0];path=pathlib.Path(j['path']);original=sha(path);usbhash=sha(incoming);st=path.stat();request={'Path':str(incoming),'Region':rid,'Name':'Clarity','Scheme':'tms'}
  timings=[]
  for version in ('r8','r9'):
   if version=='r9':launch(sys.argv[2]);assert call('state')['state']['jobs'][0]==j
   start=time.monotonic();plan=call('import-plan',request);preview=time.monotonic()-start;assert plan['registered'] and plan['canMerge'];
   if version=='r9':assert plan['compared'] and plan['missing']==0 and plan['mergeRequired']==0 and plan['duplicates']==5000,plan
   start=time.monotonic();call('start-import',{**request,'Action':'merge','Confirm':True});v=wait(lambda v:not v['importing'] and bool(v['importProgress']['phase']));elapsed=time.monotonic()-start;p=v['importProgress'];assert p['phase']=='Complete' and p['added']==0 and p['duplicates']==5000,p;assert sha(path)==original and sha(incoming)==usbhash and path.stat().st_mtime_ns==st.st_mtime_ns and v['state']['jobs'][0]==j
   if version=='r9':assert p['copied']==p['copyTotal']==0,p
   else:assert p['copied']==path.stat().st_size,p
   print(json.dumps({'version':version,'library_bytes':path.stat().st_size,'incoming_tiles':5000,'preview_seconds':round(preview,4),'merge_seconds':round(elapsed,4),'staging_bytes_copied':p['copied'],'duplicates':p['duplicates']}),flush=True)
   timings.append((preview,elapsed));stop()
  print('PASS: same r8 profile; both original hashes and registration unchanged; r9 uses zero staging bytes; no provider configured')
 finally:
  if proc and proc.poll() is None:proc.terminate();proc.wait(timeout=12)
