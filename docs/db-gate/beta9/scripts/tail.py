import pickle,sys,glob,json,hashlib
A,O=sys.argv[1],sys.argv[2]
rows,famrows,noise,art,harness=pickle.load(open(A+'/classified.pkl','rb'))
R={r['_i']:r for r in rows}
def line(i):
    r=R[i]; return f"- #{i} {r['surface']} {r['client'] or '–'} `{r['request'][:100]}` {r['cache']} — statements {r['stmts']}, scan {r['scan']}, sort {r['sort']}; {'; '.join(x.split(' [')[0].strip('`')+' '+x.split('] ')[1] for x in r['_h'])}\n"
with open(O+'/tail.md','w') as o:
    o.write(f"#### Noise rows ({len(noise)})\n\n"); [o.write(line(i)) for i in noise]
    o.write(f"\n#### Estimator-artifact-only rows ({len(art)})\n\n"); [o.write(line(i)+'') for i in art]
    o.write("\n---\n\n## 1. Every FAIL row (535)\n\nOrdered Plex → Vela → Jellyfin → Emby → MCP → console. The numbers are the sweep's own (small/large). \"Families\" gives the family codes of the row's failing statements. The failing statements of each row (hash, family, metric) follow the table, and their SQL is in Appendix A.\n\n")
    o.write(open(O+'/rows.md').read())
    o.write("\n---\n\n## Appendix A — failing statement SQL (first 600 chars; full text in `sql-by-hash.md`)\n\n")
    sqls={}
    for f in glob.glob(A+'/parts-*/*.json'):
        d=json.load(open(f))
        for side in ('Small','Large'):
            for e in d[side]:
                for q in (e['Sample']['Work'].get('Statements') or {}):
                    sqls[hashlib.sha256(q.encode()).hexdigest()[:24]]=q
    used=set(); fam={}
    for r in rows:
        for x in r['_h']:
            if x.startswith('`'):
                h=x[1:25]; used.add(h); fam[h]=x.split('[')[1].split(']')[0]
    for h in sorted(used,key=lambda h:(len(fam[h]),fam[h],h)):
        q=sqls[h].replace('\n',' '); q=q[:600]+('…' if len(q)>600 else '')
        o.write(f"- `{h}` [{fam[h]}] ({len(sqls[h])} chars): `{q}`\n")
    o.write("\n## Appendix B — routes per family\n\n")
    for c in sorted(famrows,key=lambda x:(len(x),x)):
        o.write(f"### {c}\n\n"+open(f"{O}/fam-{c}.md").read()+"\n")
print('ok',len(used))
