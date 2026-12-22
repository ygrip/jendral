import os, tempfile, subprocess, json, threading, time, pathlib, http.server, selectors, sys
# Local-only fixture. Usage: python3 test/e2e/async_wait.py /absolute/path/to/jendral
exe=str(pathlib.Path(sys.argv[1]).resolve())
with tempfile.TemporaryDirectory(prefix='jendral-wait-proof-') as d:
 p=pathlib.Path(d); counts={}; times={}; lock=threading.Lock(); gate={7:threading.Event(),8:threading.Event(),9:threading.Event()}
 class H(http.server.BaseHTTPRequestHandler):
  def do_GET(self):
   path=self.path.split('?')[0]
   if path not in ['/job/demo/7/api/json','/job/demo/8/api/json','/job/demo/9/api/json']: self.send_error(404);return
   assert self.headers.get('Authorization')=='Basic dXNlcjpmaXh0dXJlLXNlY3JldA=='
   with lock:
    counts[path]=counts.get(path,0)+1; times.setdefault(path,[]).append(time.monotonic()); n=counts[path]
   num=int(path.split('/')[3]);
   if n==1: assert gate[num].wait(8), 'foreground wait did not detach'
   data=json.dumps(dict(number=num,url='http://fixture/',building=n==1,result=None if n==1 else 'SUCCESS',timestamp=1,duration=0,actions=[],artifacts=[])).encode()
   self.send_response(200);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(data)));self.end_headers();self.wfile.write(data)
  def log_message(self,*args): pass
 http=http.server.ThreadingHTTPServer(('127.0.0.1',0),H);threading.Thread(target=http.serve_forever,daemon=True).start()
 (p/'config.toml').write_text(f'''version = 1\ndefault_org = "work"\n[orgs.work]\nurl = "http://127.0.0.1:{http.server_port}"\nusername = "user"\n[orgs.work.token]\ntype = "env"\nvalue = "FIXTURE_TOKEN"\n''')
 (p/'receiver').write_text('#!/bin/sh\n[ -z "$FIXTURE_TOKEN" ] || exit 2\n/bin/cat > "$1.tmp" && /bin/mv "$1.tmp" "$1"\n');(p/'receiver').chmod(0o700)
 env=dict(os.environ,JENDRAL_CONFIG=str(p/'config.toml'),JENDRAL_WAIT_DIR=str(p/'wait'),JENDRAL_WAIT_NOTIFY=str(p/'receiver'),JENDRAL_WAIT_TARGET=str(p/'cli-event.json'),FIXTURE_TOKEN='fixture-secret',NO_PROXY='127.0.0.1,localhost',no_proxy='127.0.0.1,localhost')
 def cli(*args, en=env):
  s=subprocess.run([exe,*args,'--json'],env=en,capture_output=True,text=True,timeout=10);assert s.returncode==0,(s.returncode,s.stdout,s.stderr);return json.loads(s.stdout)['data']
 def wait_done(id,event,expected):
  end=time.monotonic()+12
  while time.monotonic()<end:
   status=cli('build','wait-status',id)
   if status.get('delivery')=='acknowledged' and event.exists():break
   time.sleep(.1)
  else:raise AssertionError(status)
  assert status['state']=='finished' and status['status']=='success' and status['build']==expected,status
  payload=json.loads(event.read_text());assert payload['id']==id and payload['build']==expected and payload['event']=='jendral.wait.completed';return status
 t=time.monotonic();receipt=cli('build','wait','work::demo#7','--poll','1s','--timeout','10');elapsed=time.monotonic()-t;assert receipt['state']=='scheduled',(receipt,elapsed);gate[7].set()
 status=wait_done(receipt['id'],p/'cli-event.json','work::demo#7');assert len(times['/job/demo/7/api/json'])==2 and times['/job/demo/7/api/json'][1]-times['/job/demo/7/api/json'][0]>=.9,times
 print('CLI returned after %.3fs; worker finished after initial process exit; exact callback acknowledged'%elapsed,flush=True)
 # Native stdio request and disconnection, then use new CLI to read durable result.
 env2=dict(env,JENDRAL_WAIT_TARGET=str(p/'mcp-event.json'));proc=subprocess.Popen([exe,'mcp'],env=env2,stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE,bufsize=0)
 sel=selectors.DefaultSelector();sel.register(proc.stdout,selectors.EVENT_READ)
 buffer=bytearray()
 def rpc(msg):
  proc.stdin.write((json.dumps(msg)+'\n').encode());proc.stdin.flush()
  if 'id' not in msg:return None
  end=time.monotonic()+5
  while time.monotonic()<end:
   if b'\n' not in buffer:
    assert sel.select(timeout=max(0,end-time.monotonic())),('no response',msg)
    chunk=os.read(proc.stdout.fileno(),65536);assert chunk, ('MCP EOF',msg);buffer.extend(chunk)
    continue
   line,_,rest=buffer.partition(b'\n');buffer[:]=rest
   resp=json.loads(line)
   if resp.get('id')==msg['id']:return resp
  raise AssertionError(msg)
 try:
  init=rpc({'jsonrpc':'2.0','id':1,'method':'initialize','params':{'protocolVersion':'2025-06-18','capabilities':{},'clientInfo':{'name':'fixture','version':'1'}}});assert 'result' in init,init
  rpc({'jsonrpc':'2.0','method':'notifications/initialized'})
  t=time.monotonic();response=rpc({'jsonrpc':'2.0','id':2,'method':'tools/call','params':{'name':'build_wait','arguments':{'build':'work::demo#8','poll':'1s','timeoutSeconds':10}}});elapsed=time.monotonic()-t
  result=response['result'];assert not result.get('isError'),result;data=result.get('structuredContent',{});receipt=data.get('data',data)
  if 'id' not in receipt: receipt=json.loads(result['content'][0]['text'])['data']
  assert receipt['state']=='scheduled',(receipt,elapsed);gate[8].set()
 finally:
  proc.stdin.close();proc.wait(timeout=5)
 status=wait_done(receipt['id'],p/'mcp-event.json','work::demo#8');assert len(times['/job/demo/8/api/json'])==2 and times['/job/demo/8/api/json'][1]-times['/job/demo/8/api/json'][0]>=.9,times
 print('MCP returned after %.3fs; worker survived disconnected stdio; exact callback acknowledged'%elapsed,flush=True)
 # A client which negotiates logging receives the compact receipt on its own active session.
 sel.close()
 proc=subprocess.Popen([exe,'mcp'],env=dict(env,JENDRAL_WAIT_NOTIFY='',JENDRAL_WAIT_TARGET=''),stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE,bufsize=0)
 sel=selectors.DefaultSelector();sel.register(proc.stdout,selectors.EVENT_READ);buffer.clear()
 try:
  init=rpc({'jsonrpc':'2.0','id':1,'method':'initialize','params':{'protocolVersion':'2025-06-18','capabilities':{},'clientInfo':{'name':'fixture-live','version':'1'}}});assert 'result' in init,init
  rpc({'jsonrpc':'2.0','method':'notifications/initialized'})
  level=rpc({'jsonrpc':'2.0','id':2,'method':'logging/setLevel','params':{'level':'info'}});assert 'result' in level,level
  response=rpc({'jsonrpc':'2.0','id':3,'method':'tools/call','params':{'name':'build_wait','arguments':{'build':'work::demo#9','poll':'5s','timeoutSeconds':15}}})
  result=response['result'];assert not result.get('isError'),result;data=result.get('structuredContent',{});receipt=data.get('data',data)
  if 'id' not in receipt: receipt=json.loads(result['content'][0]['text'])['data']
  assert receipt['state']=='scheduled';gate[9].set()
  end=time.monotonic()+12
  while time.monotonic()<end:
   if b'\n' not in buffer:
    assert sel.select(timeout=max(0,end-time.monotonic())), 'missing live notification'
    chunk=os.read(proc.stdout.fileno(),65536);assert chunk,'MCP EOF';buffer.extend(chunk);continue
   line,_,rest=buffer.partition(b'\n');buffer[:]=rest;msg=json.loads(line)
   if msg.get('method')=='notifications/message' and msg['params'].get('logger')=='jendral.wait':
    data=msg['params']['data'];assert data['id']==receipt['id'] and data['build']=='work::demo#9' and data['status']=='success' and data['event']=='jendral.wait.completed',data;break
  else:raise AssertionError('no terminal logging notification')
  assert len(times['/job/demo/9/api/json'])==2 and times['/job/demo/9/api/json'][1]-times['/job/demo/9/api/json'][0]>=4.9,times
  print('Live MCP logging delivered exact terminal receipt; 5s poll interval verified',flush=True)
 finally:
  proc.stdin.close();proc.wait(timeout=5);sel.close()
 for f in (p/'wait').glob('*.json'): assert 'fixture-secret' not in f.read_text()
 http.shutdown()
