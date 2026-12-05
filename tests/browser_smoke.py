"""Linux Chromium test of the exact embedded web UI and local API."""
import os,sys,tempfile,subprocess,threading,http.server,json,time,pathlib,base64,io,zipfile,sqlite3,urllib.request,urllib.error,urllib.parse
from PIL import Image
from playwright.sync_api import sync_playwright
binpath=sys.argv[1] if len(sys.argv)>1 else './veil-downloader-linux'
img=io.BytesIO();Image.new('RGB',(256,256),(30,60,90)).save(img,format='PNG');tile=img.getvalue()
class Server(http.server.BaseHTTPRequestHandler):
 def do_GET(self):
  self.send_response(200);self.send_header('Content-Type','image/png');self.end_headers();self.wfile.write(tile)
 def log_message(self,*a):pass
srv=http.server.ThreadingHTTPServer(('127.0.0.1',0),Server);threading.Thread(target=srv.serve_forever,daemon=True).start()
with tempfile.TemporaryDirectory() as temp:
 root=pathlib.Path(temp);profile=root/'profile';library=root/'library';export=root/'export.zip';usb=root/'usb'
 p=subprocess.Popen([binpath,'--data',str(profile),'--no-browser'],stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True)
 try:
  print(p.stdout.readline().strip());url=p.stdout.readline().strip();assert url.startswith('http://127.0.0.1:');print('Local launcher started')
  with sync_playwright() as pw:
   b=pw.chromium.launch(executable_path='/usr/bin/chromium',args=['--no-sandbox']);page=b.new_page(viewport={'width':1420,'height':920});errs=[];page.on('pageerror',lambda err:errs.append(str(err)));page.on('dialog',lambda d:d.accept());page.goto(url);page.wait_for_function("document.querySelectorAll('#regionList input').length===52")
   assert all(page.get_by_text(s,exact=True).count()>0 for s in ['Central California','Northern California','Southern California']);print('52 regions rendered including three California regions')
   library.mkdir();page.locator('nav [data-tab=settings]').click();page.locator('#movePath').fill(str(library));page.locator('#startMove').click();page.wait_for_function("document.querySelector('#moveStatus').textContent.includes('Complete')",timeout=20000)
   page.locator('nav [data-tab=sources]').click();page.locator('#newSource').click();page.locator('#sName').fill('Local test map');page.locator('#sURL').fill(f'http://127.0.0.1:{srv.server_port}/{{z}}/{{x}}/{{y}}.png');page.locator('#sMax').fill('24');page.locator('#sAllowed').check();page.locator('#saveSource').click();page.wait_for_function("document.querySelector('#sourceList').innerText.includes('Local test map')");print('Source added through UI')
   page.locator('nav [data-tab=regions]').click();page.locator('#clearRegions').click();page.locator('#customName').fill('Test rectangle');page.locator('#customPoints').fill('-118.2,34.1\n-117.9,34.1\n-117.9,34.3\n-118.2,34.3');page.locator('#saveCustom').click();page.wait_for_function("document.querySelector('#regionList').innerText.includes('Test rectangle')");page.locator('#regionList label').filter(has_text='Test rectangle').locator('input').check();page.locator('#fit').click();row=page.locator('#mapChoices .mapchoice').filter(has_text='Local test map');print('Map choice count',row.count());row.locator('input[type=checkbox]').check();nums=row.locator('input[type=number]');nums.nth(0).fill('8');nums.nth(1).fill('8');page.locator('#estimate').click();page.wait_for_timeout(300);print('Estimate:',page.locator('#estimateResult').inner_text());page.locator('#queue').click();page.locator('nav [data-tab=downloads]').click();page.wait_for_function("document.querySelector('#jobList').innerText.includes('No active or pending downloads')",timeout=20000);print('Download completed via UI')
   page.locator('nav [data-tab=library]').click();page.locator('#selectComplete').click();page.wait_for_function("document.querySelector('#libBytes').innerText.includes('KB') && document.querySelector('#selectedBytes').innerText.includes('KB')");assert page.locator('#libCount').inner_text()=='1';assert page.locator('#selectedCount').inner_text()=='1';page.locator('#exportMode').select_option('zip');page.locator('#exportPath').fill(str(export));page.locator('#export').click();page.wait_for_function("document.querySelector('#exportStatus').innerText.includes('Export complete')",timeout=20000);assert export.exists();z=zipfile.ZipFile(export);assert z.testzip() is None;print('ZIP verified:',z.namelist());page.locator('#exportMode').select_option('usb');page.locator('#exportPath').fill(str(usb));page.locator('#overwrite').check();page.locator('#export').click();page.wait_for_function("document.querySelector('#exportStatus').innerText.includes('Export complete')",timeout=20000);assert list(usb.rglob('*.mbtiles'));print('Folder export verified')
   page.locator('nav [data-tab=regions]').click();page.screenshot(path='/tmp/veil-downloader-ui.png',full_page=True);assert not errs,errs;page.locator('#quit').click();b.close()
  p.wait(timeout=15);assert p.returncode==0,p.returncode
 finally:
  if p.poll() is None:p.terminate();p.wait(timeout=10)
srv.shutdown();print('PASS: browser workflow, zero JavaScript exceptions, clean exit')
