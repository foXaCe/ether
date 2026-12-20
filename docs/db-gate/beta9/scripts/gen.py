import pickle,json,glob,hashlib,sys,collections
A=sys.argv[1]; out=sys.argv[2]; sqlout=sys.argv[3]
rows=pickle.load(open(A+'/rows.pkl','rb'))
F={}
def fam(code,*hs):
    for h in hs: F[h]=code
fam('F1','b83049cb9a6b8a77645a6715','eba9070e16e6736e2887cae0','b42336056008c7afc6363d0e')
fam('F2','9da7b797690f4a9570fb5143','4bc2422611527119fc6e5cf9','6de3c479def466575a8f34f9','18f1c1b29b2c4583509a4e6c','8e1c63a2740714339a6107e1','bd3d30619333898a836c8948','e7e8928222afcda71a9fe5e1','62662a00ccc2f7fefdf58ca7','3ccbd062280e441e477c9492','6f7ef90743c28ddc175fe3e3','c2363d12e855e38e1127c069','e4cad4c178bda68a744fb496','01f7d37b8f1f0c0c2f295b55','22e4bd5db90efe2afbe63911','e9cc8683cf2b96a7231e8395','17dde75e7da7a79f8781ba56','62df78296482bfee4ca8187d','73cc5d40ab16818953383db2','a8764d8304c7835c3870f44f','eeb58244ef8fcf73b157c96e','c9ad381830e309bed5ba5345','12f131aff3bceec9196a10db','3dad3f6a61d072efa12f0473','7a046d707e216838a5b73e2c','3cd86e6f1bb207a54f431883','89aadc079d17c3240425f160','76480c08a18ef33d97a6cfa7','b797f038e55f5e6e789b1dce','3a60a6603fcd7b7846c5e2cc','3464810f8d83a44e768f012c','e880dc3730b67f61aee88016','8d008930db017467fa4f8f63')
fam('F3','c1c8b65a5c9780ae53d6b4fd','603a738e8243989d4b557725','c3ce0ede80568abf38a69e0d','7e6bd067e9d6110e0c8d9fa9','850683d0d2146bbd6a10c98d','e8c41bbabbe87000e5f6977f','24e76e9ebac8c84ee3943689','02c4ff3416582dadee6d4780','487ab44c19400a9ea90c6d1b','a1602e8dbded490344f1ab66','0ca4744dee4264da0c5aee7f')
fam('F4','803a2f9ddba9c2e64a04d6a5','64dd89f9fbbf27b24d3cddfa')
fam('F5','4d48702222e3d7cf7720737b','7a24bdbc633cc4873e269855','7f4d398bd84fcbbab987a663','c20c2511c3f2c653368a6869','99d403dc0bf762aec5096079','a47c89fbfbf89cf1b9011fd5','cb9a76e4a021074b2104e5e8')
fam('F6','70645b6c178fbb7535111223','cfc5fc2ce1028715d44a2307','ea77dce07737b1f7e80b8d56','255590326248cd77004c9fdb','393ac19412848ce3364dc6da','f52e54b4e8a6db439ccce730','b6c17ab54838371610f3e29e','834422a4c13f116d343a0a3e','2fd19fe30935ea1f23c8c987','735b608cb483af3e21458d1f','8c1795015629a9feb9992712')
fam('F7','81e65443290cc932232d650f','fdc49c451b2d79566d13b227')
fam('F8','4e74154eed8cd849f7c4ff10','549b6b327d36274fdf1db14d')
fam('F9','eecba159bb8a839a976434c5','51c6654b438685a184c3a6a3','03c50527feae43257d1d9df0')
fam('F10','38f930670c52ecb2374b26aa','e420f483c776a082b1a5f71c')
fam('F11','77268fde12ab0f8ea4ee45a6')
fam('F12','52d37899171f36121d683e2a','b967e409644f7c88424daf31','20449ace07317c54ac5a47ff','94a1014564d10562f211c7b0','caea521e13a28f256cdf3f1e','e91df4fde2064a6a823498fb','3986fdc6448c27acceb65afb','3e24383a87271438be77fe63','5b82fb22d87d9d7151fd85b2','0d933c82debab47e1bdfce6e','d9a308abebcf4a8622c2cee9','354a82379e6d1acee2b3728e','b058344644bcbc72e585a734','bb309a82cd81fe960515b002','e37bd8b758ad678d6d5ea184','de86f4f96fd1ea93db98f894','89319cc0147902b51dcff28f','33606371aa378c9fd0e04d8e','c531a10765143e213049133a','5ab1e3b871d80f344341e42c','f8191b1ca89f36cdde36a7fc','c08918bcbbb13d4e787968da','b8022958b4565b415bde789b','aaad05bcc47f5ad4d5f84739','7b41471d701805ed4c534b56','f8f593e5b92499f6653892a9')
fam('N','41d20f88cf65652e702d2601','b1aaf6b171ee9108916137ec','42617a017cd13af9c3e39fec','51602f095662a95b1cbdea04','9f9c3bee4d4fc9818d8221c1','1a671747bbcaf4ca55563ee5','3d9484c00bdf50c07acd5b32','5e2e4a2025f136135847f6dc','fa4e51f57128925f8035863c','806af61bda757feb3440dfe3','a08c89c1defe6cfee39483ba','b85d911008e2c06a2dafd44b','637aa662587f40b5531a1249','92c11635ab6983df7cb6389a','a80300d2a698b7409f243893','f71155d32c8300cc9279c395','65dbc0b0f36bcebf9e989041','831308151442ccb87ffad34f')
ARTIFACT={'F1','F9','F10','F11'}  # proven estimator artifacts (alias collision / equality-prefixed range)
# load full sql
sqls={}
for f in glob.glob(A+'/parts-*/*.json'):
    d=json.load(open(f))
    for side in ('Small','Large'):
        for e in d[side]:
            for q in (e['Sample']['Work'].get('Statements') or {}):
                sqls[hashlib.sha256(q.encode()).hexdigest()[:24]]=q
used=set(); missing=set()
def pair(p): return f"{p['small']}/{p['large']}"
lines=[]; tags=[]
order={'plex':0,'vela':1,'jellyfin':2,'emby':3,'mcp':4,'console':5}
rows.sort(key=lambda r:(order.get(r['surface'],9),r['request'],r['client'],r['scenario'],r['cache']))
famrows=collections.defaultdict(list); noise=[]; artifact_only=[]; harness=[]
for i,r in enumerate(rows,1):
    fs=[]; hs=[]
    for f in r['fingerprint_diffs']:
        h=f['fingerprint']; used.add(h)
        c=F.get(h); 
        if c is None: missing.add(h); c='?'
        fs.append(c)
        m=[]
        if f.get('count'): m.append('calls '+pair(f['count']))
        if f.get('scan_rows'): m.append('scan '+pair(f['scan_rows']))
        if f.get('sort_rows'): m.append('sort '+pair(f['sort_rows']))
        hs.append(f"`{h}` [{c}] {', '.join(m)}")
    issue=any(v.startswith(('small:','large:')) for v in r['verdicts'])
    if issue: fs.append('F14'); harness.append(i)
    if r.get('omitted_fingerprints'): hs.append(f"+{r['omitted_fingerprints']} more (capped by the report)")
    fset=sorted(set(fs),key=lambda x:(len(x),x))
    for c in fset: famrows[c].append(i)
    if fset and all(c=='N' for c in fset): noise.append(i)
    elif fset and all(c in ARTIFACT|{'N'} for c in fset) and any(c in ARTIFACT for c in fset): artifact_only.append(i)
    r['_i']=i; r['_f']=fset; r['_h']=hs
pickle.dump((rows,famrows,noise,artifact_only,harness),open(A+'/classified.pkl','wb'))
with open(out,'w') as o:
    o.write('| # | Surface | Client | Request | Scenario | Cache | Statements S/L | Scan rows S/L | Sort rows S/L | DB time S/L | Verdicts | Families |\n|---:|---|---|---|---|---|---:|---:|---:|---:|---|---|\n')
    for r in rows:
        req=r['request'].replace('|','\\|')
        if len(req)>110: req=req[:107]+'…'
        o.write(f"| {r['_i']} | {r['surface']} | {r['client'] or '–'} | `{req}` | {r['scenario'][:40] or '–'} | {r['cache']} | {r['stmts']} | {r['scan']} | {r['sort']} | {r['dbtime']} | {'; '.join(r['verdicts'])} | {' '.join(r['_f'])} |\n")
    o.write('\n#### Failing statements per row\n\n')
    for r in rows:
        if r['_h']:
            o.write(f"- **#{r['_i']}** {r['surface']} {r['client'] or ''} `{r['request'][:90]}` {r['cache']}: " + '; '.join(r['_h']) + '\n')
with open(sqlout,'w') as o:
    o.write('# Full SQL of every failing statement hash, run 50554134277 (int/beta9 b5d3018617)\n\nHash = first 12 bytes of sha256(collapsed SQL), as printed by the route sweep.\n\n')
    for h in sorted(used, key=lambda h:(F.get(h,'?'),h)):
        o.write(f"## {h} [{F.get(h,'?')}]\n\n```sql\n{sqls.get(h,'(not found)')}\n```\n\n")
print('rows',len(rows),'missing fam',missing,'noise',len(noise),'artifact-only',len(artifact_only),'harness',len(harness))
for c in sorted(famrows,key=lambda x:(len(x),x)): print(c,len(famrows[c]))
