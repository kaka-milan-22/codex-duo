# Only the registration of task_report is removed. No turn, output or evidence is simulated.
import json, os, subprocess, sys
proc = subprocess.Popen([os.environ['REAL_CODEX'], *sys.argv[1:]], stdin=subprocess.PIPE)
for line in sys.stdin.buffer:
    msg = json.loads(line)
    if msg.get('method') == 'thread/start':
        params = msg['params']
        tools = params.get('dynamicTools', [])
        if any(t.get('name') == 'task_report' for t in tools):
            params['dynamicTools'] = [t for t in tools if t.get('name') != 'task_report']
            with open(os.environ['FILTER_LOG'], 'a') as f:
                print('removed task_report from thread/start',file=f)
            line = json.dumps(msg).encode()+b'\n'
    proc.stdin.write(line)
    proc.stdin.flush()
proc.stdin.close()
sys.exit(proc.wait())
