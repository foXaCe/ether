import json,glob,hashlib,sys
D=sys.argv[1]
want=set(sys.argv[2:])
done=set()
for f in glob.glob(D+'/parts-*/*.json'):
    d=json.load(open(f))
    for side in ('Small','Large'):
        for e in d[side]:
            for q in (e['Sample']['Work'].get('Statements') or {}):
                h=hashlib.sha256(q.encode()).hexdigest()[:24]
                if h in want and h not in done:
                    done.add(h); print('=====',h,len(q)); print(q); print()
