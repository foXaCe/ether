import sqlite3,json,glob,hashlib,sys,re
D=sys.argv[1]; db=sys.argv[2]; subs=json.loads(sys.argv[3]); want=sys.argv[4:]
sqls={}
for f in glob.glob(D+'/parts-*/*.json'):
    d=json.load(open(f))
    for side in ('Small','Large'):
        for e in d[side]:
            for q in (e['Sample']['Work'].get('Statements') or {}):
                sqls[hashlib.sha256(q.encode()).hexdigest()[:24]]=q
con=sqlite3.connect(f'file:{db}?mode=ro&immutable=1',uri=True)
def reg(name):
    con.create_function(name,-1,lambda *a: None)
for h in want:
    q=sqls[h]
    for a,b in subs: q=q.replace(a,b)
    for _ in range(10):
        try:
            rows=con.execute('EXPLAIN QUERY PLAN '+q,[None]*q.count('?')).fetchall(); break
        except sqlite3.OperationalError as ex:
            m=re.search(r'no such function: (\w+)',str(ex))
            if m: reg(m.group(1)); continue
            rows=[('ERR',str(ex),0,'')]; break
    print('=====',h)
    for r in rows: print('  ',r[0],r[1],r[3])
