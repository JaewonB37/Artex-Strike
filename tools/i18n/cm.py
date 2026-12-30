"""주석 번역 도구.  dump <repo> <budget> <mode> | apply <repo> <translation file>
dump은 한자가 있는 주석 블록을 뽑아 items.json에 저장하고 출력한다."""
import sys,re,json,subprocess,os,io
sys.stdout.reconfigure(encoding='utf-8')
HERE=os.path.dirname(os.path.abspath(__file__))
han=re.compile(r'[\u4e00-\u9fff]')

def c_comments(s):
    """(start,end,kind) of comments in Go/TS source."""
    i,n=0,len(s); out=[]
    while i<n:
        c=s[i]
        if c=='/' and s.startswith('//',i):
            j=s.find('\n',i); j=n if j<0 else j
            if s[j-1:j]=='\r': j-=1
            out.append((i,j,'line')); i=j
        elif c=='/' and s.startswith('/*',i):
            j=s.find('*/',i+2); j=n if j<0 else j+2
            out.append((i,j,'block')); i=j
        elif c in '"\'':
            j=i+1
            while j<n and s[j]!=c and s[j]!='\n':
                j+=2 if s[j]=='\\' else 1
            i=j+1
        elif c=='`':
            j=s.find('`',i+1); i=n if j<0 else j+1
        else: i+=1
    return out

def units(s):
    """번역 단위: (start,end,indent,kind,[lines])"""
    res=[]; group=None
    for a,b,k in c_comments(s):
        ls=s.rfind('\n',0,a)+1
        own=not s[ls:a].strip(); ind=s[ls:a]
        if k=='line' and own:
            if group and group[2]==ind and s[group[1]:a].replace('\r','')=='\n'+ind:
                group[1]=b; group[4].append(s[a+2:b])
            else:
                if group: res.append(group)
                group=[a,b,ind,'line',[s[a+2:b]]]
            continue
        if group: res.append(group); group=None
        if k=='line': res.append([a,b,None,'trail',[s[a+2:b]]])
        else: res.append([a,b,None,'block',s[a:b].replace('\r','').split('\n')])
    if group: res.append(group)
    def todo(t):
        h=len(han.findall(t)); return h>0 and h*9>len(re.findall(r'[A-Za-z]',t)) and h>len(re.findall(r'[\uac00-\ud7a3]',t))*0.7
    return [u for u in res if todo('\n'.join(u[4]))]

def files(repo,mode):
    fs=subprocess.run(['git','-C',repo,'ls-files'],capture_output=True).stdout.decode().split('\n')
    if mode=='go': return [f for f in fs if f.endswith('.go') and not f.endswith('_test.go')]
    if mode=='gotest': return [f for f in fs if f.endswith('_test.go')]
    if mode=='ts': return [f for f in fs if f.endswith(('.ts','.tsx'))]

def dump(repo,budget,mode):
    items=[];size=0;total=0
    for f in files(repo,mode):
        s=open(os.path.join(repo,f),encoding='utf-8',newline='').read()
        us=units(s)
        total+=sum(len(han.findall('\n'.join(u[4]))) for u in us)
        for u in us:
            if size>=budget: break
            items.append([f]+u); size+=len('\n'.join(u[4]))
    json.dump(items,open(os.path.join(HERE,'items.json'),'w',encoding='utf-8'),ensure_ascii=False)
    print(f'# {mode}: 남은 한자 {total}, 이번 항목 {len(items)}')
    prev=None
    for i,it in enumerate(items):
        if it[0]!=prev: print('##',it[0]); prev=it[0]
        print(f'@{i}'); print('\n'.join(it[5]))

def apply(repo,path):
    items=json.load(open(os.path.join(HERE,'items.json'),encoding='utf-8'))
    tr={};cur=None
    for l in open(path,encoding='utf-8').read().split('\n'):
        m=re.fullmatch(r'@(\d+)',l)
        if m: cur=int(m[1]); tr[cur]=[]
        elif cur is not None: tr[cur].append(l)
    byfile={}
    for i,lines in tr.items():
        while lines and not lines[-1].strip(): lines.pop()
        byfile.setdefault(items[i][0],[]).append((items[i],lines))
    done=0
    for f,l in byfile.items():
        p=os.path.join(repo,f)
        s=open(p,encoding='utf-8',newline='').read()
        nl='\r\n' if '\r\n' in s else '\n'
        for it,lines in sorted(l,key=lambda x:-x[0][1]):
            _,a,b,ind,kind,old=it
            assert lines,(f,old)
            if kind=='line': new=(nl+ind).join('//'+x for x in lines)
            elif kind=='trail': new='//'+' '.join(x.strip() if k else x for k,x in enumerate(lines))
            else:
                new=nl.join(lines); assert new.startswith('/*') and new.endswith('*/'),(f,new)
            assert s[a:b].startswith(('//','/*')),(f,a)
            s=s[:a]+new+s[b:]; done+=1
        open(p,'w',encoding='utf-8',newline='').write(s)
    print(f'applied {done}/{len(items)}; files {len(byfile)}')

if sys.argv[1]=='dump': dump(sys.argv[2],int(sys.argv[3]),sys.argv[4])
else: apply(sys.argv[2],sys.argv[3])
