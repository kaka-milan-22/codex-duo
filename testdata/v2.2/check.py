"""Cross-check raw Duo event streams and durable receipts. No terminal parsing."""
from datetime import datetime
import json
from pathlib import Path
import sys

if not __debug__:
    raise SystemExit("Assertions required. Run without Python optimization.")
if len(sys.argv) > 2:
    raise SystemExit("usage: uv run --no-project testdata/v2.2/check.py [PRIVATE_CASE_DIRECTORY]")
base = Path(sys.argv[1]) if len(sys.argv) == 2 else Path(__file__).resolve().parent
if not (base / "repro/A.jsonl").is_file():
    raise SystemExit("Private event fixtures required. Captured runs are excluded from the release.")

def read(folder, file):
    return [json.loads(line) for line in (folder / file).read_text().splitlines()]

def rows(events, kind):
    return [e for e in events if e['event'] == kind]

def check_receipts(case, a, b, trace):
    # Compare every journal event with its producer and the consuming Master.
    ids = sorted(e['event_id'] for e in trace)
    for phase, source in [('persisted', a+b), ('queued', a+b), ('delivered', a), ('acknowledged', a)]:
        stream = rows(source, 'lifecycle.' + phase)
        assert sorted(e['event_id'] for e in stream) == ids, (case, phase)
        for e in stream:
            item = trace[e['sequence'] - 1]
            for key in ('task_id', 'event_id'):
                assert e[key] == item[key], (case, phase, key)
            if phase != 'queued' or 'project_id' in e:
                assert e['project_id'] == item['project_id'], case
            if phase == 'acknowledged':
                assert all(e.get(k) == v for k, v in item.items()), case
            if phase == 'persisted':
                assert e['pid'] == item['pid'] and e['name'] == item['agent'], case
                assert e['pid'] in {r['pid'] for r in rows(source, 'start') if r['name'] == e['name']}, case
                if 'agent_pid' in e:  # added after the early development captures
                    assert e['agent_pid'] == item['pid'], case
                assert e['current_state'] == item['current_state'], case
    # Socket ACKs have a separate lifetime. Two exiting Workers received no
    # final ACK in their captured streams, despite durable Master receipts.
    missing = []
    for sender, receiver in [(a, b), (b, a)]:
        sent = rows(sender, 'message.sent')
        received = rows(receiver, 'message.received')
        acks = [e['id'] for e in rows(sender, 'message.ack')]
        assert len(set(acks)) == len(acks)
        assert sorted(e['id'] for e in sent) == sorted(e['id'] for e in received), case
        assert set(acks) <= {e['id'] for e in sent}
        for msg in sent:
            matches = [e for e in received if e['id'] == msg['id']]
            assert len(matches) == 1 and matches[0]['kind'] == msg['kind'], case
            assert matches[0]['peer'] == msg['thread'] and matches[0]['thread'] == msg['peer'], case
            if msg['id'] not in acks:
                missing.append((msg['role'], msg['kind']))
    assert missing == ([('worker', 'closed')] if case in ('crash', 'app-exit') else []), case
    return len(rows(a+b, 'message.ack')), len(rows(a+b, 'message.sent'))

def check(case, expected):
    folder = base / case
    a = (read(folder, 'A1.jsonl') if (folder / 'A1.jsonl').exists() else []) + read(folder, 'A.jsonl')
    b = read(folder, 'B.jsonl')
    calls = sum(item["tool"] == "task_report" for item in rows(b, "tool"))
    assert len(rows(a, 'task.assigned')) == 1, case
    if case == 'repro':
        assert calls == 0 and not rows(a, 'review.started')
        assert rows(b,'turn.completed')[-1]['status']=='completed'
        assert any(r['test'] and r['exit']==0 for r in rows(b,'command.completed'))
        assert all(rows(agent,'task.closed')[-1]['state']=='CANCELED' for agent in (a,b))
        print('repro: V2.1 defect reproduced')
        return
    book=json.loads((folder/'receipts.json').read_text())
    trace=book['events']
    task=trace[0]['task_id']
    assert task == rows(a,'task.assigned')[0]['task_id']
    assert len({r['event_id'] for r in trace})==len(trace)
    assert len({r['project_id'] for r in trace})==1
    for i,r in enumerate(trace):
        assert r['task_id']==task and r['sequence']==i+1 and r['thread_id'] and r['pid']>0
        assert r['previous_state']==(trace[i-1]['current_state'] if i else '')
        assert r['attempt_id']==f"{task}/{r['attempt']}"
        assert datetime.fromisoformat(r['timestamp'])<=datetime.fromisoformat(r['delivered_at'])<=datetime.fromisoformat(r['acknowledged_at'])
    assert trace[-1]['current_state']==expected
    alerts = rows(a,'notification.acknowledged')
    assert book['notified_at'] and len(alerts) == 1 and alerts[0]['event_id']==trace[-1]['event_id']
    assert alerts[0]['state'] == expected and alerts[0]['task_id'] == task
    ack, sent = check_receipts(case, a, b, trace)
    if expected != 'PASS' or book.get('delivery_steps'):
        assert len([r for r in rows(a,'turn.started') if r['origin']=='alert' and r['turn']==alerts[0]['turn']]) == 1
    decisions=rows(a,'review.result')
    if case in ('auto','final-auto','normal','detached'):
        assert [r['review']['verdict'] for r in decisions]==['FAIL','PASS']
        assert [r['exit'] for r in decisions]==[1,0]
    if case in ('auto','final-auto','busy','recover','limit','rc'):
        assert calls==0 and all(r['report_source']=='automatic' for r in book['results'])
    if case in ('normal','release','final-release','reject','detached'):
        assert calls==len(decisions) and all(r['report_source']=='task_report' for r in book['results'])
    if case=='busy':
        queued=rows(a,'action.queued')[0]
        assert queued['kind']=='review' and queued['time']<rows(a,'turn.completed')[1]['time']<rows(a,'review.started')[0]['time']
    if case=='recover':
        assert len(rows(a,'thread.bound'))==2 and len(rows(b,'thread.bound'))==1
        assert rows(b,'work.report')[0]['time']<rows(a,'thread.bound')[1]['time']
    if case=='limit':
        assert len(decisions)==4 and len(rows(a,'fix.sent'))==3
        assert all(r['review']['verdict']=='FAIL' for r in decisions)
    if expected=='PASS' or case=='limit':
        assert len(rows(a,'review.started'))==len(book['results'])==len(decisions)==len(rows(b,'work.started'))
        for i,(r,d) in enumerate(zip(book['results'],decisions)):
            assert d['snapshot']==rows(b,'work.report')[i]['snapshot']
            assert r['thread_id']==book['worker_thread'] and r['turn_id']!=d['turn']
            for who,turn in ((a,d['turn']),(b,r['turn_id'])):
                evidence=[v for v in rows(who,'command.completed') if v['turn']==turn]
                assert any(v['test'] and v['exit']==d['exit'] for v in evidence)
                if who is a:
                    assert any(v['read'] and v['exit']==0 for v in evidence)
    else:
        assert not decisions and len(rows(b,'work.started'))==1
        assert any(r['origin']=='alert' for r in rows(a,'turn.started'))
    if case in ('release','final-release','reject','drift'):
        steps=book['delivery_steps']
        assert sum(r['phase']=='commit' for r in steps)==1
        if case=='reject':
            assert steps[-1]['phase']=='push' and steps[-1]['result']=='FAILED' and steps[-1]['exit']!=0
        else:
            assert all(r['result']=='SUCCEEDED' for r in steps)
            if case=='drift':
                assert any(e['current_state']=='STALE' for e in trace)
                assert len(decisions)==2 and decisions[0]['snapshot']!=decisions[1]['snapshot']
                assert not any(r['phase']=='push' for r in steps)
            else:
                assert [r['phase'] for r in steps]==['stage','commit','push','tag','local-release']
                assert len({r['commit'] for r in steps[1:]})==1
    if case == 'normal':
        assert [(s['phase'], s['result'], s['exit']) for s in book['delivery_steps']] == [
            ('stage', 'SUCCEEDED', 0), ('commit', 'FAILED', 128)]
    print(f"{case}: {expected}, {len(trace)} lifecycle ACK, socket ACK={ack}/{sent}, task_report={calls}, reviews={len(decisions)}")

check('repro','CANCELED')
for case in ('auto','normal','recover','busy','detached','release','reject','drift','final-auto','final-release','rc'):
    check(case,'PASS')
for case,expected in [('app-exit','INTERRUPTED'),('crash','INTERRUPTED'),('offline','INTERRUPTED'),('timeout','TIMEOUT'),('cancel','CANCELED'),('limit','FAILED')]:
    check(case,expected)
