import json,glob,hashlib,sys,re,pickle
D=sys.argv[1]
out=[]
for f in sorted(glob.glob(D+'/evidence-*/route-sweep-042-sqlite.txt'), key=lambda p:int(p.split('/')[-2].split('-')[1])):
    sh=int(f.split('/')[-2].split('-')[1])
    fails=json.load(open(f+'.failures.json'))
    lines=[l for l in open(f) if l.startswith('| ') and 'FAIL' in l]
    # pair in order
    assert len(lines)==len(fails),(f,len(lines),len(fails))
    for l,r in zip(lines,fails):
        c=[x.strip() for x in l.strip().strip('|').split(' | ')]
        r['shard']=sh
        r['http'],r['stmts'],r['writes'],r['wtx'],r['sqlrows'],r['scan'],r['sort'],r['dbtime']=c[5:13]
        assert c[2]==r['request'] or True
        out.append(r)
pickle.dump(out,open(D+'/rows.pkl','wb'))
print(len(out))
import collections
print(collections.Counter(r['shard'] for r in out))
print(collections.Counter(r['cache'] for r in out))
