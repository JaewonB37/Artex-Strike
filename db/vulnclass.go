package db

// Canonical vulnerability classes (vulnclass) and alias normalization.
// Background: models report vulnclass as free text (SQLi/SQL注入/sql_injection, etc.).
// This file defines a stable English whitelist + alias map so the write layer
// (RecordFindingTx/add_goal) folds synonyms into a single canonical key while
// preserving unknown custom inputs verbatim.

import "strings"

// VulnClassList is the canonical English category whitelist (used in DB storage,
// prompt guidance, and report ordering).
var VulnClassList = []string{
	"Injection", // SQL/command/LDAP/XPath/template injection, etc.
	"XSS",
	"Unauthorized Access", // IDOR/broken access control
	"Weak Password",       // default credentials/simple passwords
	"Arbitrary File Upload",
	"Arbitrary File Read", // path traversal/LFI/arbitrary download
	"Deserialization",
	"RCE", // remote code/command execution
	"SSRF",
	"XXE",
	"Information Disclosure", // sensitive data/source/backup/directory listing
	"Privilege Escalation",   // local privesc
	"Authentication Bypass",
	"Business Logic",    // payment/captcha/race condition, etc.
	"Denial of Service",
	"MITM",                // plaintext/weak crypto/cert issues
	"Known Vulnerability", // CVE/N-day match (put ID in name)
	"Misconfiguration",    // CORS/service misconfiguration, etc.
	"Other",
}

// vulnClassAliases maps variant strings (lowercased, stripped of spaces/hyphens/underscores)
// to canonical English keys. Legacy Chinese canonical names and Korean variants are
// preserved as alias keys so historical/multilingual inputs still normalize cleanly.
var vulnClassAliases = map[string]string{
	// Injection
	"injection": "Injection", "注入": "Injection",
	"sqli": "Injection", "sql注入": "Injection", "sql_injection": "Injection", "sql injection": "Injection",
	"sqlinjection": "Injection", "commandinjection": "Injection", "命令注入": "Injection", "ldap注入": "Injection",
	"模板注入": "Injection", "ssti": "Injection", "nosql注入": "Injection",
	"xpath注入": "Injection", "注入漏洞": "Injection", "promptinjection": "Injection",
	"cmdinjection": "Injection",
	"주입": "Injection", "sql주입": "Injection", "sql인젝션": "Injection", "명령주입": "Injection", "명령어주입": "Injection",
	"커맨드인젝션": "Injection", "템플릿주입": "Injection", "인젝션": "Injection", "주입취약점": "Injection",
	// XSS
	"xss": "XSS", "crosssitescripting": "XSS", "存储型xss": "XSS", "反射型xss": "XSS",
	"domxss": "XSS", "跨站脚本": "XSS",
	"크로스사이트스크립팅": "XSS", "반사형xss": "XSS", "저장형xss": "XSS",
	// Unauthorized Access
	"unauthorizedaccess": "Unauthorized Access", "未授权访问": "Unauthorized Access",
	"idor": "Unauthorized Access", "越权": "Unauthorized Access", "水平越权": "Unauthorized Access", "垂直越权": "Unauthorized Access",
	"未授权": "Unauthorized Access", "unauthorized": "Unauthorized Access",
	"brokenaccesscontrol": "Unauthorized Access", "访问控制": "Unauthorized Access", "权限绕过": "Unauthorized Access",
	"비인가접근": "Unauthorized Access", "무단접근": "Unauthorized Access", "권한우회": "Unauthorized Access",
	"수평권한상승": "Unauthorized Access", "수직권한상승": "Unauthorized Access", "접근제어취약점": "Unauthorized Access", "접근제어미흡": "Unauthorized Access",
	// Weak Password
	"weakpassword": "Weak Password", "弱口令": "Weak Password",
	"默认凭据": "Weak Password", "defaultcredentials": "Weak Password",
	"默认密码": "Weak Password", "弱密码": "Weak Password", "口令爆破": "Weak Password", "bruteforce": "Weak Password",
	"약한비밀번호": "Weak Password", "취약한비밀번호": "Weak Password", "기본계정": "Weak Password", "기본비밀번호": "Weak Password", "무차별대입": "Weak Password",
	// Arbitrary File Upload
	"arbitraryfileupload": "Arbitrary File Upload", "任意文件上传": "Arbitrary File Upload",
	"文件上传": "Arbitrary File Upload", "任意文件上传漏洞": "Arbitrary File Upload", "unrestrictedfileupload": "Arbitrary File Upload",
	"fileupload": "Arbitrary File Upload", "上传漏洞": "Arbitrary File Upload", "webshell": "Arbitrary File Upload",
	"임의파일업로드": "Arbitrary File Upload", "파일업로드": "Arbitrary File Upload", "웹셸": "Arbitrary File Upload",
	// Arbitrary File Read
	"arbitraryfileread": "Arbitrary File Read", "任意文件读取": "Arbitrary File Read",
	"lfi": "Arbitrary File Read", "路径穿越": "Arbitrary File Read", "目录穿越": "Arbitrary File Read", "pathtraversal": "Arbitrary File Read",
	"任意文件下载": "Arbitrary File Read", "任意文件包含": "Arbitrary File Read", "文件包含": "Arbitrary File Read",
	"fileread": "Arbitrary File Read", "localfileinclusion": "Arbitrary File Read",
	"임의파일읽기": "Arbitrary File Read", "파일읽기": "Arbitrary File Read", "경로순회": "Arbitrary File Read",
	"디렉터리순회": "Arbitrary File Read", "임의파일다운로드": "Arbitrary File Read", "파일포함": "Arbitrary File Read",
	// Deserialization
	"deserialization": "Deserialization", "反序列化": "Deserialization",
	"反序列化漏洞": "Deserialization", "java反序列化": "Deserialization",
	"insecuredeserialization": "Deserialization",
	"역직렬화": "Deserialization", "안전하지않은역직렬화": "Deserialization",
	// RCE
	"rce": "RCE", "remotecodeexecution": "RCE", "远程代码执行": "RCE", "远程命令执行": "RCE",
	"命令执行": "RCE", "代码执行": "RCE", "命令注入漏洞": "RCE", "oscommandinjection": "RCE",
	"원격코드실행": "RCE", "원격명령실행": "RCE", "명령실행": "RCE", "코드실행": "RCE", "코드주입": "RCE",
	// SSRF
	"ssrf": "SSRF", "serversiderequestforgery": "SSRF", "服务端请求伪造": "SSRF",
	"서버측요청위조": "SSRF",
	// XXE
	"xxe": "XXE", "xmlexternalentity": "XXE", "xml实体注入": "XXE",
	"xml외부개체": "XXE", "xml외부엔티티": "XXE",
	// Information Disclosure
	"informationdisclosure": "Information Disclosure", "信息泄露": "Information Disclosure",
	"敏感信息泄露": "Information Disclosure", "信息泄漏": "Information Disclosure",
	"源码泄露": "Information Disclosure", "备份文件": "Information Disclosure", "目录列表": "Information Disclosure", "directorylisting": "Information Disclosure",
	"堆栈泄露": "Information Disclosure", "debug信息泄露": "Information Disclosure", "泄露": "Information Disclosure",
	"정보유출": "Information Disclosure", "정보노출": "Information Disclosure", "민감정보유출": "Information Disclosure", "민감정보노출": "Information Disclosure",
	"소스코드유출": "Information Disclosure", "디렉터리리스팅": "Information Disclosure",
	// Privilege Escalation
	"privilegeescalation": "Privilege Escalation", "权限提升": "Privilege Escalation",
	"提权": "Privilege Escalation", "privesc": "Privilege Escalation",
	"本地提权": "Privilege Escalation", "提权漏洞": "Privilege Escalation",
	"권한상승": "Privilege Escalation", "로컬권한상승": "Privilege Escalation",
	// Authentication Bypass
	"authenticationbypass": "Authentication Bypass", "认证绕过": "Authentication Bypass",
	"authbypass": "Authentication Bypass", "登陆绕过": "Authentication Bypass",
	"登录绕过": "Authentication Bypass", "身份认证绕过": "Authentication Bypass",
	"인증우회": "Authentication Bypass", "로그인우회": "Authentication Bypass",
	// Business Logic
	"businesslogic": "Business Logic", "逻辑漏洞": "Business Logic",
	"业务逻辑": "Business Logic", "支付逻辑": "Business Logic",
	"验证码绕过": "Business Logic", "逻辑缺陷": "Business Logic", "重放攻击": "Business Logic", "竞态": "Business Logic",
	"논리취약점": "Business Logic", "비즈니스로직": "Business Logic", "비즈니스로직취약점": "Business Logic", "경쟁상태": "Business Logic", "레이스컨디션": "Business Logic",
	// Denial of Service
	"denialofservice": "Denial of Service", "拒绝服务": "Denial of Service",
	"dos": "Denial of Service", "ddos": "Denial of Service", "慢速攻击": "Denial of Service",
	"서비스거부": "Denial of Service",
	// MITM
	"mitm": "MITM", "中间人劫持": "MITM",
	"中间人攻击": "MITM", "明文传输": "MITM", "弱加密": "MITM",
	"证书问题": "MITM", "https降级": "MITM", "arp欺骗": "MITM",
	"중간자공격": "MITM", "중간자탈취": "MITM", "평문전송": "MITM",
	// Known Vulnerability
	"knownvulnerability": "Known Vulnerability", "已知漏洞": "Known Vulnerability",
	"cve": "Known Vulnerability", "nday": "Known Vulnerability",
	"永恒之蓝": "Known Vulnerability", "历史漏洞": "Known Vulnerability", "组件漏洞": "Known Vulnerability",
	"알려진취약점": "Known Vulnerability", "기존취약점": "Known Vulnerability",
	// Misconfiguration
	"misconfiguration": "Misconfiguration", "配置错误": "Misconfiguration",
	"错误配置": "Misconfiguration", "cors": "Misconfiguration",
	"安全配置": "Misconfiguration", "服务配置": "Misconfiguration",
	"설정오류": "Misconfiguration", "구성오류": "Misconfiguration", "보안설정오류": "Misconfiguration",
	// Other
	"other": "Other", "uncategorized": "Other", "未知": "Other", "其他": "Other", "기타": "Other", "알수없음": "Other",
}

// NormalizeVulnClass folds a reported vulnclass into its canonical English key.
// Case, whitespace, hyphens, and underscores are ignored; unknown inputs are
// preserved (TrimSpace). Empty strings stay empty for upstream validation.
func NormalizeVulnClass(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	key := strings.ToLower(strings.NewReplacer("-", "", "_", "", " ", "", "　", "").Replace(s))
	if v, ok := vulnClassAliases[key]; ok {
		return v
	}
	if strings.HasPrefix(key, "cve") || strings.HasPrefix(key, "ms") && isDigits(key[2:]) {
		return "Known Vulnerability"
	}
	for _, c := range VulnClassList {
		if strings.EqualFold(c, s) {
			return c
		}
	}
	return s
}

// VulnClassPromptText returns the canonical whitelist joined with "/" for prompt schemas.
func VulnClassPromptText() string {
	return strings.Join(VulnClassList, "/")
}

// isDigits reports whether s contains only ASCII digits.
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
