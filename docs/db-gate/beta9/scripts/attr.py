import json,glob,hashlib,sys,itertools
A,F=sys.argv[1],sys.argv[2]
s=json.load(open(F+'/small.counts.json'));l=json.load(open(F+'/large.counts.json'))
s['catalog_titles']=32395;l['catalog_titles']=323950
res={}
for f in glob.glob(A+'/parts-*/*.json'):
    d=json.load(open(f))
    L={json.dumps(e['Key'],sort_keys=True):e['Sample'] for e in d['Large']}
    for e in d['Small']:
        k=json.dumps(e['Key'],sort_keys=True)
        if k not in L: continue
        a=e['Sample']['Work'].get('Statements') or {}; b=L[k]['Work'].get('Statements') or {}
        for q in a:
            if q in b and (b[q]['ScanRows']>a[q]['ScanRows'] or b[q]['SortRows']>a[q]['SortRows']):
                h=hashlib.sha256(q.encode()).hexdigest()[:24]
                if h in res: continue
                ca,cb=max(a[q]['Count'],1),max(b[q]['Count'],1)
                res[h]=(a[q]['Count'],b[q]['Count'],a[q]['ScanRows']//ca,b[q]['ScanRows']//cb,a[q]['SortRows']//ca,b[q]['SortRows']//cb,q[:120])
for h,(c1,c2,s1,s2,o1,o2,q) in res.items():
    def m(x,y):
        if x==0 and y==0: return ''
        hits=[t for t in s if s[t]==x and l.get(t)==y]
        if not hits:
            hits=[f'{t}+{u}' for t,u in itertools.combinations([t for t in s if s[t]<=x and s[t]>0],2) if s[t]+s[u]==x and l.get(t,0)+l.get(u,0)==y][:3]
        if not hits:
            hits=[f'{k}x{t}' for t in s for k in (2,3,4) if s[t]*k==x and l.get(t,0)*k==y][:3]
        return hits
    print(h,'calls',c1,c2,'scan/call',s1,s2,m(s1,s2),'sort/call',o1,o2,m(o1,o2),'|',q[:90])
