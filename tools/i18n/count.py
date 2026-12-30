import subprocess,re,collections,sys
sys.stdout.reconfigure(encoding="utf-8")
han=re.compile('[\u4e00-\u9fff]')
files=subprocess.check_output(['git','-c','core.quotepath=false','ls-files']).decode().split('\n')
g=collections.defaultdict(lambda:[0,0,[]])
for f in files:
    if not f: continue
    try: s=open(f,encoding='utf-8').read()
    except Exception: continue
    n=len(han.findall(s))
    if not n: continue
    if f.endswith('_test.go'): k='go_test'
    elif f.endswith('.go'): k='go'
    elif f.endswith(('.ts','.tsx','.js','.mjs')): k='ts'
    elif f.endswith('.md'): k='md'
    elif f.endswith('.json'): k='json'
    else: k='other'
    g[k][0]+=n; g[k][1]+=1; g[k][2].append((n,f))
for k,(n,c,l) in g.items():
    print(k,n,c)
    for x in sorted(l,reverse=True)[:14]: print('   ',*x)
