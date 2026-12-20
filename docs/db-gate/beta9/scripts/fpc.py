import pickle,collections,sys
rows=pickle.load(open(sys.argv[1]+'/rows.pkl','rb'))
d=collections.defaultdict(collections.Counter); sql={}
for r in rows:
    for f in r['fingerprint_diffs']:
        sql[f['fingerprint']]=f['sql']
        if f.get('count'): d[f['fingerprint']][(f['count']['small'],f['count']['large'])]+=1
for h,c in sorted(d.items(), key=lambda kv:-sum(kv[1].values())):
    print(h, dict(c.most_common(6)), '|', sql[h][:110])
