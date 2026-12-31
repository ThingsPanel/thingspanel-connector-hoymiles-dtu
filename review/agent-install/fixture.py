import json,time,sys
from http.server import ThreadingHTTPServer,BaseHTTPRequestHandler
from urllib.parse import urlsplit,parse_qs
mode=sys.argv[1]
seq=0
class H(BaseHTTPRequestHandler):
    def do_GET(self):
        global seq
        u=urlsplit(self.path)
        print('SYNTHETIC_DTU_REQUEST',u.path,flush=True)
        if u.path=='/api/livedata/status':
            a=[{"serial":"123456","name":"A","reachable":True,"poll_enabled":True,"data_age":1,"AC":{"0":{"Power":{"v":0,"u":"W"}}}},{"serial":"654321","name":"B","reachable":True,"poll_enabled":True,"data_age":1,"AC":{"0":{"Power":{"v":95,"u":"W"}}}}]
            q=parse_qs(u.query).get("inv",[])
            obj={"inverters":[x for x in a if x["serial"] in q] if q else a}
        elif u.path=='/api/inverter/list':
            seq+=1
            first="abcdef" if mode!="changed" or seq%2==1 else "fedcba"
            obj={"inverter":[{"id":1,"serial":first,"name":"A","enabled":True},{"id":2,"serial":"ba9876","name":"B","enabled":True}]}
        elif u.path=='/api/index':
            obj={"inverter":[{"id":1,"is_avail":True,"ts_last_success":int(time.time())},{"id":2,"is_avail":True,"ts_last_success":int(time.time())}]}
        elif u.path=='/api/live':
            obj={"ch0_fld_names":["P_AC","YieldTotal","Temp"]}
        elif u.path.startswith('/api/inverter/id/'):
            obj={"ch":[[0 if u.path.endswith('/1') else 95,42,23.5]]}
        else:self.send_error(404);return
        raw=json.dumps(obj).encode();self.send_response(200);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(raw)));self.end_headers();self.wfile.write(raw)
ThreadingHTTPServer(('0.0.0.0',8080),H).serve_forever()
