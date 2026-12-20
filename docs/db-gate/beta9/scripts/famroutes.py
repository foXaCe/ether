import pickle,collections,sys
rows,famrows,noise,art,harness=pickle.load(open(sys.argv[1]+'/classified.pkl','rb'))
R={r['_i']:r for r in rows}
for c in sorted(famrows,key=lambda x:(len(x),x)):
    g=collections.defaultdict(list)
    for i in famrows[c]:
        r=R[i]; g[(r['surface'],r['request'].split('?')[0])].append(i)
    with open(f"{sys.argv[2]}/fam-{c}.md",'w') as o:
        o.write(f"Rows: {len(famrows[c])}. Routes ({len(g)}):\n\n")
        for (s,p),ids in sorted(g.items()):
            o.write(f"- {s} `{p}` — rows {', '.join('#'+str(x) for x in ids)}\n")
print(len(noise),len(art),len(harness))
