# Re-implements internal/app/perf_route_sweep_plans_test.go sqlite() on a collapsed statement and attributes each counted loop.
import sqlite3,json,glob,hashlib,sys,re
A,F,db,subs=sys.argv[1],sys.argv[2],sys.argv[3],json.loads(sys.argv[4]); want=sys.argv[5:]
sqls={}
for f in glob.glob(A+'/parts-*/*.json'):
    d=json.load(open(f))
    for side in ('Small','Large'):
        for e in d[side]:
            for q in (e['Sample']['Work'].get('Statements') or {}):
                sqls[hashlib.sha256(q.encode()).hexdigest()[:24]]=q
counts=json.load(open(F+'/'+db+'.counts.json')); counts['catalog_titles']=32395 if db=='small' else 323950
con=sqlite3.connect(f'file:{F}/{db}.db?mode=ro&immutable=1',uri=True)
phys={r[0].lower():r[0] for r in con.execute("select name from sqlite_schema where type='table'")}
for h in want:
    q=sqls[h]
    for a,b in subs: q=q.replace(a,b)
    for _ in range(10):
        try: rows=con.execute('EXPLAIN QUERY PLAN '+q,[None]*q.count('?')).fetchall(); break
        except sqlite3.OperationalError as ex:
            m=re.search(r'no such function: (\w+)',str(ex))
            if m: con.create_function(m.group(1),-1,lambda *a:None); continue
            print('=====',h,'ERR',ex); rows=None; break
    if rows is None: continue
    loops=[];sorts={}
    for i,p,_,det in rows:
        if det.startswith('USE TEMP B-TREE'): sorts[p]=sorts.get(p,0)+1; continue
        kind,_,rest=det.partition(' '); name,_,access=rest.partition(' ')
        if kind not in('SCAN','SEARCH') or not name or 'VIRTUAL TABLE INDEX' in access: continue
        loops.append((i,p,name,kind=='SCAN',' INDEX ' in access,any(c in access for c in '<>'),det))
    aliases={}
    for m in re.finditer(r'(?i)\b(?:FROM|JOIN)\s+',q):
        mm=re.match(r'(?i)^(?:main\.)?(\w+)(?:\s+(?:AS\s+)?(\w+))?',q[m.end():])
        if mm and mm.group(2): aliases[mm.group(2).lower()]=mm.group(1)
    tot_scan=tot_sort=0
    print('=====',h)
    for i,p,name,scan,indexed,rng,det in loops:
        sc=scan and not indexed; sc_n=sorts.get(p,0)
        if not sc and (sc_n==0 or (not scan and not rng)): continue
        t=aliases.get(name.lower(),name)
        if t.lower() not in phys: continue
        n=counts.get(phys[t.lower()],0)
        via='' if t==name else f' (alias {name}->{t})'
        print(f'   counted: "{det}" -> table {t}{via} n={n} scan={n if sc else 0} sort={n*sc_n}')
        tot_scan+=n if sc else 0; tot_sort+=n*sc_n
    print('   TOTAL scan',tot_scan,'sort',tot_sort)
