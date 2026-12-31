import json,sys,time
from urllib.request import urlopen
from urllib.parse import urlencode
phase=sys.argv[1]
for i in range(60):
    try:
        with urlopen('http://hoymiles-dtu:9001/health',timeout=2) as r:
            if json.load(r)['serviceIdentifier']=='hoymiles-dtu':break
    except OSError:time.sleep(.5)
else:raise RuntimeError('connector not ready')
kind='ahoy' if phase.startswith('ahoy') or phase=='changed' else 'opendtu'
v={'base_url':'http://172.31.225.11:8080' if phase=='denied' else 'http://172.31.225.10:8080','source_id':'site-'+kind,'kind':kind}
q=urlencode({'voucher':json.dumps(v),'page':1,'page_size':10})
with urlopen('http://hoymiles-dtu:9001/api/v1/plugin/device/list?'+q,timeout=25) as r:obj=json.load(r)
if phase in ('denied','changed'):
    assert obj.get('code')!=200
    print('PASS',phase,'rejected')
    sys.exit(0)
assert obj.get('code')==200,obj.get('code')
d=obj['data'];assert d['total']==2 and len(d['list'])==2,d
mapping={}
for item in d['list']:
    pc=json.loads(item['protocol_config']);mapping[pc['remote_id']]=pc['device_number']
assert set(mapping)==({'abcdef','ba9876'} if kind=='ahoy' else {'123456','654321'}),mapping
import pathlib
p=pathlib.Path('/lab/identity.json')
data=json.loads(p.read_text() or '{}')
if phase.endswith('ready'):
    data[kind]=mapping
    p.write_text(json.dumps(data))
else:assert data[kind]==mapping
print('PASS',phase,'two inventory identities stable')
