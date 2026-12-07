"""Check the release EXE against local Stratum fixtures; no miner or public pool needed."""
from contextlib import ExitStack
from hashlib import sha256
import json
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time


def listen():
    sock = socket.socket()
    sock.bind(('127.0.0.1', 0))
    sock.listen()
    sock.settimeout(6)
    return sock


def address(sock):
    return '127.0.0.1:%d' % sock.getsockname()[1]


def exchange(stack, conn):
    stack.enter_context(conn)
    conn.settimeout(6)
    stream = stack.enter_context(conn.makefile('rb'))
    return (lambda msg: conn.sendall(json.dumps(msg).encode() + b'\n'),
            lambda: json.loads(stream.readline(65536)))


def run(exe, scenario):
    with ExitStack() as stack:
        tmp = Path(stack.enter_context(tempfile.TemporaryDirectory()))
        user, extra, fee, extra_fee = [stack.enter_context(listen()) for _ in range(4)]
        with listen() as web_port, listen() as miner_port:
            bind, admin, dest = address(miner_port), address(web_port), miner_port.getsockname()
        legacy = scenario == 'legacy-prefix-on-primary'
        pool = dict(name='local', coin='xmr', connection={'bind': bind},
                    upstream={'address': address(user)},
                    fee={'pct': 1, 'wallet': 'fee', 'upstream': {'address': address(fee)}})
        if scenario != 'native':
            pool.update(coin='auto', prlUpstream={'address':address(extra)})
        if legacy:
            pool['moUpstream'] = {'address':address(extra)}
            pool['fee']['moUpstream'] = {'address':address(extra_fee)}
        cfg = tmp/'fixture.yml'
        cfg.write_text(json.dumps({'pools':[pool], 'webui':{'bind':admin,'auth':{'passwd':'local-test'}}}),encoding='utf-8')
        with subprocess.Popen([exe, '-config', cfg], cwd=tmp, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as proc:
            try:
                deadline = time.monotonic()+8
                while True:
                    try:
                        client=socket.create_connection(dest, timeout=1)
                        break
                    except OSError:
                        if proc.poll() is not None or time.monotonic() >= deadline: raise
                        time.sleep(.05)
                send, receive = exchange(stack, client)
                login = 'mixed:wallet.rig' if legacy else 'wallet.rig'
                perf = {'rx/0':130,'ghostrider':300}
                send({'id':10,'method':'login','params':{'login':login,'pass':'user-only','agent':'XMRig/test','algo':list(perf),'algo-perf':perf}})
                push, request = exchange(stack, user.accept()[0])
                auth = request()
                assert auth['params']['login']=='wallet.rig' and auth['params']['algo-perf']==perf
                reply = {'id':auth['id'],'result':{'id':'SID','status':'OK'},'error':None}
                if scenario=='native':
                    push({'method':'mining.set_extranonce','params':['aa',4]})
                    reply['result'].update(algo='ghostrider',extra_nonce='aa')
                    push(reply)
                    ack = receive()
                    assert ack['id']==10 and ack['result']==reply['result'] and receive()['method']=='mining.set_extranonce'
                else:
                    alg = 'rx/graft' if legacy else 'rx/0'
                    reply['result']['job'] = {'job_id':'first','id':'SID','algo':alg,'target':'ffff0000'}
                    push(reply)
                    ack = receive()
                    assert ack['id']==10 and ack['result']['job']==reply['result']['job']
                push({'method':'mining.notify','algo':'ghostrider','params':['next','prev']})
                actual = receive()
                assert actual['method']=='mining.notify' and actual['algo']=='ghostrider' and actual['params']==['next','prev']
                send({'id':11,'method':'mining.submit','params':[login,'next','fixture']})
                submit = request()
                assert submit['params']==['wallet.rig','next','fixture']
                push({'id':submit['id'],'result':True,'error':None})
                ack = receive()
                assert ack['id']==11 and ack['result'] is True
                _, fee_login = exchange(stack, fee.accept()[0])
                params = fee_login()['params']
                assert params['login']=='fee.rig' and params['algo']==['rx/0'] and params['pass']=='x' and 'algo-perf' not in params
                return scenario
            finally:
                proc.terminate()


if __name__=='__main__':
    exe = Path(sys.argv[1]).resolve()
    result = {'exe_sha256':sha256(exe.read_bytes()).hexdigest(), 'passed':[run(exe,case) for case in ('native','rx-to-native','legacy-prefix-on-primary')]}
    if len(sys.argv)>2:
        report=Path(sys.argv[2]); report.parent.mkdir(parents=True,exist_ok=True)
        report.write_text(json.dumps(result,indent=2)+'\n',encoding='utf-8')
    print(result)
