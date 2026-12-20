import json,glob,hashlib,sys
D=sys.argv[1]; pat=sys.argv[2]; phase=sys.argv[3]; client=sys.argv[4] if len(sys.argv)>4 else None
for f in glob.glob(D+'/parts-*/*.json'):
    d=json.load(open(f))
    S={(e['Key']['Surface'],e['Key']['Method'],e['Key']['Pattern'],e['Key']['Phase'],e['Key']['Client'],e['Key']['Variant']):e['Sample'] for e in d['Small']}
    L={(e['Key']['Surface'],e['Key']['Method'],e['Key']['Pattern'],e['Key']['Phase'],e['Key']['Client'],e['Key']['Variant']):e['Sample'] for e in d['Large']}
    for k in S:
        if pat not in k[2] or k[3]!=phase or (client is not None and k[4]!=client) or k not in L: continue
        s,l=S[k]['Work'].get('Statements') or {},L[k]['Work'].get('Statements') or {}
        print('###',f.split('/')[-2],k,'stmts',S[k]['Trace']['queries'],L[k]['Trace']['queries'],'rows',S[k]['Trace']['rows'],L[k]['Trace']['rows'])
        for q in sorted(set(s)|set(l), key=lambda q:-(abs(l.get(q,{}).get('Count',0)-s.get(q,{}).get('Count',0)))):
            a,b=s.get(q,{}),l.get(q,{})
            if a.get('Count',0)!=b.get('Count',0) or b.get('ScanRows',0)>a.get('ScanRows',0) or b.get('SortRows',0)>a.get('SortRows',0):
                print(f"  {hashlib.sha256(q.encode()).hexdigest()[:24]} calls {a.get('Count',0)}/{b.get('Count',0)} scan {a.get('ScanRows',0)}/{b.get('ScanRows',0)} sort {a.get('SortRows',0)}/{b.get('SortRows',0)} | {q[:160]}")
        break
