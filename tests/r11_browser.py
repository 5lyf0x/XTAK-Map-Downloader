"""Browser regression using embedded HTML/CSS/JS with live-shaped mocked state."""
from pathlib import Path
from playwright.sync_api import sync_playwright
import shutil,re,json
root=Path(__file__).resolve().parents[1]
with sync_playwright() as pw:
 b=pw.chromium.launch(executable_path=shutil.which('chromium'),args=['--no-sandbox']);p=b.new_page(viewport={'width':1440,'height':1000});errors=[];p.on('pageerror',lambda e:errors.append(str(e)));p.set_default_timeout(9000)
 try:
  p.set_content(re.sub(r'<script[^>]*>.*?</script>','',(root/'web/index.html').read_text(),flags=re.S));p.add_style_tag(content=(root/'web/style.css').read_text());p.evaluate(r'''()=>{Object.defineProperty(window,'sessionStorage',{value:{getItem:()=> 'test',setItem:()=>{}}});window.fixtureCalls=[];window.capacityClock={};let originalSetTimeout=window.setTimeout.bind(window),originalClearTimeout=window.clearTimeout.bind(window);let timerId=1000000;window.setTimeout=(fn,ms,...args)=>{if(ms!==300000)return originalSetTimeout(fn,ms,...args);let id=++timerId;capacityClock[id]={fn,ms};return id};window.clearTimeout=id=>{if(id in capacityClock)delete capacityClock[id];else originalClearTimeout(id)};window.fireCapacityTimer=()=>{let id=Object.keys(capacityClock)[0],f=capacityClock[id].fn;delete capacityClock[id];return f()};window.fixtureProblem='';const r=(id,name)=>({id,properties:{name},geometry:{coordinates:[]}});let ca=r('CA-S','Southern California'),nv=r('NV','Nevada'),ut=r('UT','Utah');let s={id:'esri',name:'Esri - Clarity',scheme:'tms',format:'jpg',allowed:true,minZoom:0,maxZoom:22};let job=(id,region,status,partialAccepted=false)=>({id,region,source:s,lo:17,hi:17,done:15,estimate:20,failed:0,missing:0,path:'C:\\Maps\\'+id+'.mbtiles',status,partialAccepted});window.fixtureState={jobs:[job('ca1',ca,'Complete'),job('ca2',ca,'Incomplete',true),job('nv1',nv,'Downloading')],sources:[s],dark:true,library:'C:\\Maps'};window.fetch=async(url,opt)=>{let path=url.split('/api/')[1],req=opt?.body?JSON.parse(opt.body):null;fixtureCalls.push([path,req]);if(path==='map-style')fixtureState.mapStyle=req.Style;let data=path==='state'?{state:fixtureState,libraryError:fixtureProblem}:path==='regions'?[ca,nv,ut]:(path==='storage'||path==='storage?capacity=0')?{maps:Object.fromEntries(fixtureState.jobs.map(j=>[j.id,{bytes:1000,status:'ok',metadata:{min:5,max:17,tiles:15,status:'ok'}}])),bytes:3000}:path==='library-capacity'?{path:fixtureState.library,volume:fixtureState.library.slice(0,2),capacity:{free:412490000000,total:999520000000}}:path==='drives'?[]:path==='queue'?{results:['Queued: Southern California / Esri - Clarity']}:{};return {ok:true,json:async()=>data}};window.confirm=()=>true;}''');p.add_script_tag(content=(root/'web/app.js').read_text())
  p.wait_for_function("fixtureCalls.filter(x=>x[0]==='library-capacity').length===1")
  p.wait_for_function("document.querySelector('#libFree').textContent.includes('412.49')")
  assert p.locator('header .mark').count()==0
  assert p.locator('header h1').inner_text()=='XTAK Offline Map Downloader'
  assert p.locator('#libFreeLabel').inner_text()=='Library disk free / capacity (C:)'
  first=p.evaluate('Object.keys(capacityClock)[0]')
  p.locator('nav [data-tab=library]').click()
  p.wait_for_function("fixtureCalls.filter(x=>x[0]==='library-capacity').length===2")
  second=p.evaluate('Object.keys(capacityClock)[0]');assert first!=second
  assert p.locator('#libRegionFilter').get_attribute('aria-label')=='Filter region'
  assert p.locator('label').filter(has_text='Filter region').count()==0
  rects=[p.locator('#'+x).bounding_box() for x in ['libRegionFilter','selectShown','selectComplete']]
  assert max(r['y'] for r in rects)-min(r['y'] for r in rects)<1,rects
  assert all(r['height']==38 for r in rects),rects
  assert p.locator('#libraryList').get_by_role('button',name='Extend Zoom',exact=True).count()==2
  assert p.evaluate("getComputedStyle(document.querySelector('#libraryList .lib-actions')).textAlign")=='right'
  # Normal status polls do not query capacity or reset its clock.
  p.evaluate('load(true)');p.evaluate('load(true)')
  assert p.evaluate("fixtureCalls.filter(x=>x[0]==='library-capacity').length")==2
  assert p.evaluate('Object.keys(capacityClock)[0]')==second
  assert p.evaluate("fixtureCalls.some(x=>x[0]==='storage?capacity=0')")
  p.evaluate('fireCapacityTimer()');p.wait_for_function("fixtureCalls.filter(x=>x[0]==='library-capacity').length===3")
  # Simulated successful relocation, reconnect and missing-drive state.
  p.evaluate(r"fixtureState.library='D:\\Maps'; load(true)")
  p.wait_for_function("document.querySelector('#libFreeLabel').textContent.includes('(D:)') && document.querySelector('#libFree').textContent.includes('412.49')")
  p.evaluate("fixtureProblem='map library unavailable'; load(true)")
  p.wait_for_function("document.querySelector('#libFree').textContent==='Drive unavailable'")
  p.evaluate("fixtureProblem=''; load(true)")
  p.wait_for_function("document.querySelector('#libFree').textContent.includes('412.49')")
  assert p.evaluate('Object.keys(capacityClock).length')==1
  # Capture the actual embedded r11 UI with demo records for the manual.
  p.evaluate("fixtureState.jobs[2].status='Complete'; load(true)")
  p.wait_for_function("document.querySelectorAll('#libraryList tbody tr').length===3")
  p.locator('#library').screenshot(path='/tmp/r11-library-guide.png')
  p.locator('#libraryList').get_by_role('button',name='Extend Zoom',exact=True).first.click()
  assert p.locator('#extendTitle').inner_text()=='Extend Zoom'
  p.locator('#extendDialog').screenshot(path='/tmp/r11-extend-guide.png')
  assert not errors,errors
  print('PASS: logo removed; Extend Zoom; aligned inventory controls and row actions; capacity startup, library entry, five-minute timer reset, poll separation, path change, unavailable and reconnect; screenshots')
 finally:b.close()
