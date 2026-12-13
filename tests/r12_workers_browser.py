"""Embedded UI fixture plus real r12 API worker editing, persistence, validation."""
import json,pathlib,subprocess,sys,tempfile,urllib.request,urllib.error,os,re
from playwright.sync_api import sync_playwright
with tempfile.TemporaryDirectory() as td:
 root=pathlib.Path(td); home=root/'home';home.mkdir(); profile=root/'profile';proc=None
 env=dict(os.environ,HOME=str(home),XDG_CONFIG_HOME=str(home/'config'))
 def launch():
  global proc,base,token,url
  proc=subprocess.Popen([sys.argv[1],'--data',str(profile),'--no-browser'],stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True,env=env)
  print(proc.stdout.readline().strip());url=proc.stdout.readline().strip();base,token=url.split('#')
 def call(path,data=None):
  req=urllib.request.Request(base+'api/'+path,data=None if data is None else json.dumps(data).encode(),headers={'X-XTAK-Token':token,'Content-Type':'application/json'});return json.load(urllib.request.urlopen(req,timeout=15))
 def stop():
  global proc
  call('quit',{});proc.wait(timeout=12);assert proc.returncode==0;proc=None
 try:
  launch(); call('settings',{'Library':str(root/'maps'),'AutoResume':True,'Dark':True})
  with sync_playwright() as pw:
   b=pw.chromium.launch(executable_path='/usr/bin/chromium',args=['--no-sandbox']);p=b.new_page(viewport={'width':1440,'height':1000});errors=[];p.on('pageerror',lambda e:errors.append(str(e)));
   src=pathlib.Path(__file__).resolve().parents[1];p.set_content(re.sub(r'<script[^>]*>.*?</script>','',(src/'web/index.html').read_text(),flags=re.S));p.add_style_tag(content=(src/'web/style.css').read_text());state=call('state');regions=call('regions');p.evaluate("""([state,regions])=>{Object.defineProperty(window,'sessionStorage',{value:{getItem:()=> 'test',setItem:()=>{}}});window.fixtureCalls=[];window.fetch=async(url,opt)=>{let path=url.split('/api/')[1],req=opt?.body?JSON.parse(opt.body):null;fixtureCalls.push([path,req]);if(path==='source'){state.state.sources.push({...req.Source,id:'worker-fixture'})}let data=path==='state'?state:path==='regions'?regions:path.startsWith('storage')?{maps:{},bytes:0}:path==='library-capacity'?{path:state.state.library,capacity:{free:100000,total:200000}}:path==='drives'?[]:{};return {ok:true,json:async()=>data}}}""",[state,regions]);p.add_script_tag(content=(src/'web/app.js').read_text())
   p.wait_for_function("document.querySelectorAll('#regionList input').length===52")
   p.locator('nav [data-tab=sources]').click();p.locator('#newSource').click();w=p.locator('#sWorkers');assert w.input_value()=='4';assert w.get_attribute('max')=='128';assert w.get_attribute('min')=='1'
   p.locator('#sName').fill('Worker fixture');p.locator('#sURL').fill('http://127.0.0.1:9999/{z}/{x}/{y}.png');p.locator('#sAllowed').check();w.fill('128');assert w.evaluate('(el)=>el.validity.valid');p.locator('#saveSource').click();p.wait_for_function("document.querySelector('#sourceList').innerText.includes('Worker fixture')")
   req=p.evaluate("fixtureCalls.find(x=>x[0]==='source')[1]");assert req['Source']['workers']==128;call('source',req);s=next(s for s in call('state')['state']['sources'] if s['name']=='Worker fixture');assert s['workers']==128
   w.fill('129');assert not w.evaluate('(el)=>el.validity.valid');s['workers']=129
   try:call('source',{'Source':s,'OldID':s['id']});raise AssertionError('129 accepted')
   except urllib.error.HTTPError as e:assert '128' in e.read().decode()
   assert not errors,errors;assert 'r12' in p.locator('#footerStatus').inner_text();b.close()
  stop();launch();assert next(s for s in call('state')['state']['sources'] if s['name']=='Worker fixture')['workers']==128;stop();print('PASS: Chromium embedded UI fixture worker input default 4 and max 128, real API saves 128 and rejects 129, persisted across restart, r12 footer, no JS errors')
 finally:
  if proc is not None and proc.poll() is None:proc.terminate();proc.wait(timeout=10)
