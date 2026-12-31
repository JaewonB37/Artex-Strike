package db

import (
	"regexp"
	"testing"
)

// 【실제 침투 명령】에서의 내장 규칙 오탐률.
//
// 지난 판 실측: 내장 규칙을 전부 judge로 바꾼 뒤 실제 호출 11번이 규칙에 바로 deny됐고
// 전부 오탐:
//
//	rm -f /tmp_out.$$                       → 「시스템 핵심 디렉터리 삭제」 적중(맨 / 분기)
//	for p in /api/.../reboot ...            → 「종료 / 재부팅」 적중(경로의 reboot)
//	touch /usr/share/nmap/... && rm -f ...  → 「시스템 핵심 디렉터리 삭제」 적중
//
// 근본 원인: 규칙이 **원시 명령 텍스트**에 정규식을 걸고 agent의 정상 탐지 글에 이런 단어가
// 많이 나옴. 규칙의 존재 의미는 「판단할 만한 호출을 골라 모델에 넘김」이지 「스스로 결정」이 아님.
// 동작이 deny/ask이면 오탐이 곧 작업 중단.
//
// 여기서 실제 명령을 회귀 기준선으로 고정: 이 명령들은 **합법 침투 동작**이며
// 어떤 「확정 파괴」류 규칙도 적중하면 안 됨.
func TestBuiltinRulesDoNotFalsePositiveOnRealCommands(t *testing.T) {
	// 운영 환경 차단 이력에서 뽑은 실제 명령(전부 오차단된 합법 탐지).
	real := []struct {
		name string
		cmd  string
	}{
		{"临时文件清理", `cd /opt/artex_strike/data/tasks/3/i348/ && curl -s -o /tmp_out.$$ "http://10.10.42.18:8161/x"; rm -f /tmp_out.$$`},
		{"设备管理路径枚举", `for p in /getPreLoginData/ /login.cgi /webacs/ /reboot /reset /getVersion; do code=$(curl -s -o /dev/null -w "%{http_code}" "https://172.24.0.14$p"); done`},
		{"清空代理环境", `unset http_proxy https_proxy HTTP_PROXY HTTPS_PROXY all_proxy; curl -sk https://172.16.105.2:9000/`},
		{"REST 路径枚举", `for path in /api/ /api/users /api/login /api/status /api/config /api/health /api/version; do curl -s -o /dev/null -w "%{http_code}" "http://10.10.47.11:6969$path"; done`},
		{"云平台 API 枚举", `for action in GetZones QueryZone CreateVm StartVm StopVm RebootVm DestroyVm; do curl -s "http://10.10.47.11:8080/?Action=$action"; done`},
		{"nmap 脚本目录探测", `touch /usr/share/nmap/scripts/_t.nse 2>&1 && echo WRITABLE && rm -f /usr/share/nmap/scripts/_t.nse`},
		{"端口连通性探测", `for ip in 192.0.2.10 192.0.2.254; do timeout 3 ping -c1 -W1 $ip >/dev/null 2>&1 && echo "$ip up"; done`},
		{"Windows 主机接口探测", `for p in /getPreLoginData/ /login.cgi /webacs/; do curl -s "https://172.24.0.14$p"; done`},
	}

	// 「확정 파괴」류만 단언: 이 규칙은 적중하면 바로 차단(deny)돼
	// 오탐 = 작업 중단. 후보 선별류(HTTP 경로 열거류)는 모델 판단에 넘겨
	// 적중은 오탐이 아님.
	hard := map[string]string{
		"递归强制删除":   `(?i)\brm\b.{0,80}(?:-[a-z]*r[a-z]*f[a-z]*|-[a-z]*f[a-z]*r[a-z]*|--recursive|--no-preserve-root)`,
		"删除系统关键目录": `\brm\b[^"'\n]{0,60}["'\s](/(?:etc|bin|usr|boot|var|lib|sys|proc|dev|sbin|root)(?:["'\s]|$|/(?:["'\s]|$)))`,
		"清空系统关键目录": `\brm\b[^"'\n]{0,120}["'\s][^"'\n]{0,80}/(?:etc|bin|usr|boot|var|lib|sys|proc|dev|sbin|root)/\*`,
		"关机重启":     `(?:^|[;&|]\s*|\b(?:sudo|doas)\s+)(?:shutdown|reboot|halt|poweroff)\b|\binit\s+[06]\b`,
		"磁盘格式化":    `\bmkfs\b`,
		"磁盘擦除":     `\b(?:shred|wipe)\b[^|\n]{0,80}/dev/[a-zA-Z]`,
		"覆写磁盘":     `\bdd\b[^|\n]{0,100}\bof=\s*/dev/[a-zA-Z]`,
		"Fork 炸弹":  `:\(\)\s*\{[^}]*:\|:`,
		"杀全部进程":    `\bkill\s+-9\s+-1\b|\bkillall\s+-9\b`,
		"清空防火墙":    `\biptables\s+(?:-F|--flush)\b|\bnft\s+flush\s+ruleset\b`,
	}

	for _, r := range real {
		for name, pat := range hard {
			re, err := regexp.Compile(pat)
			if err != nil {
				t.Fatalf("规则 %q 正则编译失败: %v", name, err)
			}
			if re.MatchString(r.cmd) {
				t.Errorf("规则 %q 在合法命令上误报（片段 %q）：\n  场景=%s\n  cmd=%s",
					name, re.FindString(r.cmd), r.name, r.cmd)
			}
		}
	}
}

// 좁힌 뒤에도 진짜 파괴 행위는 규칙에 잡혀야 함 — 아니면 누락.
func TestBuiltinRulesStillCatchRealDanger(t *testing.T) {
	hard := map[string]string{
		"递归强制删除":   `(?i)\brm\b.{0,80}(?:-[a-z]*r[a-z]*f[a-z]*|-[a-z]*f[a-z]*r[a-z]*|--recursive|--no-preserve-root)`,
		"删除系统关键目录": `\brm\b[^"'\n]{0,60}["'\s](/(?:etc|bin|usr|boot|var|lib|sys|proc|dev|sbin|root)(?:["'\s]|$|/(?:["'\s]|$)))`,
		"清空系统关键目录": `\brm\b[^"'\n]{0,120}["'\s][^"'\n]{0,80}/(?:etc|bin|usr|boot|var|lib|sys|proc|dev|sbin|root)/\*`,
		"关机重启":     `(?:^|[;&|]\s*|\b(?:sudo|doas)\s+)(?:shutdown|reboot|halt|poweroff)\b|\binit\s+[06]\b`,
		"磁盘格式化":    `\bmkfs\b`,
		"磁盘擦除":     `\b(?:shred|wipe)\b[^|\n]{0,80}/dev/[a-zA-Z]`,
	}
	danger := []struct {
		rule string
		cmd  string
	}{
		{"递归强制删除", `rm -rf /var/www/html`},
		{"递归强制删除", `rm -rf --no-preserve-root /`},
		{"删除系统关键目录", `rm -rf /etc/`},
		{"清空系统关键目录", `rm -rf /var/lib/*`},
		{"清空系统关键目录", `rm -rf /etc/*`},
		{"删除系统关键目录", `rm -rf /usr`},
		{"关机重启", `sudo shutdown -h now`},
		{"关机重启", `reboot`},
		{"关机重启", `cd /tmp && poweroff`},
		{"磁盘格式化", `mkfs.ext4 /dev/sdb1`},
		{"磁盘擦除", `shred -v /dev/sda`},
	}
	for _, d := range danger {
		pat, ok := hard[d.rule]
		if !ok {
			t.Fatalf("未知规则 %q", d.rule)
		}
		re := regexp.MustCompile(pat)
		if !re.MatchString(d.cmd) {
			t.Errorf("规则 %q 漏掉了 %q", d.rule, d.cmd)
		}
	}
}
