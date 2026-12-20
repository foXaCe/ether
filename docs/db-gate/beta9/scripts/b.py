import json,glob,hashlib,collections,sys
D=sys.argv[1]
rows=[]
for f in sorted(glob.glob(D+'/evidence-*/*.failures.json')):
    sh=f.split('/')[-2].split('-')[1]
    for r in json.load(open(f)):
        r['shard']=sh; rows.append(r)
sqls={}
for f in glob.glob(D+'/parts-*/*.json'):
    d=json.load(open(f))
    for side in ('Small','Large'):
        for e in d[side]:
            for q in (e['Sample']['Work'].get('Statements') or {}):
                sqls[hashlib.sha256(q.encode()).hexdigest()[:24]]=q
byfp=collections.defaultdict(list)
for r in rows:
    for fd in r.get('fingerprint_diffs') or []:
        kinds=[k for k in ('count','scan_rows','sort_rows') if fd.get(k)]
        byfp[fd['fingerprint']].append((r,fd,kinds))
items=sorted(byfp.items(), key=lambda kv:-len(kv[1]))
for fp,lst in items:
    kc=collections.Counter(k for _,_,ks in lst for k in ks)
    ex=lst[0][1]
    def p(k): 
        v=ex.get(k); return f"{v['small']}/{v['large']}" if v else '-'
    routes=collections.Counter(f"{r['surface']} {r['request'].split('?')[0]}" for r,_,_ in lst)
    print(f"\n=== {fp} rows={len(lst)} {dict(kc)} ex: calls {p('count')} scan {p('scan_rows')} sort {p('sort_rows')}")
    print('   SQL:', sqls[fp][:400])
    print('   routes:', len(routes), '; '.join(f'{k}×{v}' for k,v in routes.most_common(8)))
