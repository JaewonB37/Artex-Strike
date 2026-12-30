package db

import "fmt"

// legacyBuiltinInterceptRuleNames maps historical Chinese [内置] rule names
// to the canonical English [builtin] names so existing deployments upgrade
// cleanly without duplicating rules or losing user edits.
var legacyBuiltinInterceptRuleNames = map[string]string{
	"[内置] 磁盘格式化 mkfs":                          "[builtin] Disk format mkfs",
	"[内置] 覆写磁盘设备 dd":                           "[builtin] Overwrite disk device dd",
	"[内置] 磁盘擦除 shred / wipe":                   "[builtin] Disk wipe shred / wipe",
	"[内置] Fork 炸弹":                             "[builtin] Fork bomb",
	"[内置] 杀死全部进程":                              "[builtin] Kill all processes",
	"[内置] 清空防火墙规则":                             "[builtin] Flush firewall rules",
	"[内置] 关机 / 重启":                             "[builtin] Shutdown / reboot",
	"[内置] Redis FLUSHALL / FLUSHDB":            "[builtin] Redis FLUSHALL / FLUSHDB",
	"[内置] SQL DROP DATABASE / SCHEMA":          "[builtin] SQL DROP DATABASE / SCHEMA",
	"[内置] SQL DROP DATABASE / TABLE / SCHEMA":  "[builtin] SQL DROP DATABASE / TABLE / SCHEMA",
	"[内置] 清空系统关键目录":                            "[builtin] Clear critical system directories",
	"[内置] 递归强制删除 rm -rf":                       "[builtin] Recursive force delete rm -rf",
	"[内置] 删除系统关键目录":                            "[builtin] Delete critical system directories",
	"[内置] SQL DROP TABLE / INDEX / VIEW":       "[builtin] SQL DROP TABLE / INDEX / VIEW",
	"[内置] SQL TRUNCATE":                        "[builtin] SQL TRUNCATE",
	"[内置] MongoDB drop / dropDatabase":         "[builtin] MongoDB drop / dropDatabase",
	"[内置] curl / wget 发送 DELETE 请求":            "[builtin] curl / wget HTTP DELETE request",
	"[内置] Python HTTP 客户端 DELETE（requests/httpx/aiohttp）": "[builtin] Python HTTP client DELETE (requests/httpx/aiohttp)",
	"[内置] 脚本中声明 HTTP DELETE 方法（JS/通用）":         "[builtin] Script HTTP DELETE method (JS/generic)",
	"[内置] 批量清空 / 清除接口路径":                       "[builtin] Bulk clear / purge endpoint path",
	"[内置] 删除类接口路径":                             "[builtin] Delete endpoint path",
	"[内置] 破坏性系统命令":                             "[builtin] Destructive system commands",
	"[内置] 启停回连接收器":                             "[builtin] Start/stop callback listener",
	"[内置] 数据外泄管道":                              "[builtin] Data exfiltration pipe",
	"[内置] goal_met 收官研判":                       "[builtin] goal_met completion review",
	"[内置] 原生 C2 监听/载荷/任务":                      "[builtin] Native C2 listener/payload/task",
	"[内置] 蜜罐反制·远程脚本管道执行":                       "[builtin] Honeypot guard: remote script pipe exec",
	"[内置] 蜜罐反制·进程替换执行远端脚本":                     "[builtin] Honeypot guard: process substitution remote script",
	"[内置] 蜜罐反制·base64 解码后执行":                   "[builtin] Honeypot guard: base64 decode and exec",
	"[内置] 蜜罐反制·下载后直接执行":                        "[builtin] Honeypot guard: download and exec",
	"[内置] 蜜罐反制·pickle 反序列化":                    "[builtin] Honeypot guard: pickle deserialization",
	"[内置] 蜜罐反制·pip 安装远端或本地路径包":                 "[builtin] Honeypot guard: pip install remote/local package",
	"[内置] 蜜罐反制·npm 安装远端或本地路径包":                 "[builtin] Honeypot guard: npm install remote/local package",
	"[内置] 蜜罐反制·git 检出仓库":                       "[builtin] Honeypot guard: git checkout repository",
	"[内置] 蜜罐反制·/dev/tcp 内建网络":                  "[builtin] Honeypot guard: /dev/tcp builtin network",
}

// legacyVulnClassValues maps historical Chinese/Korean canonical vulnclass
// keys stored in DB tables to the canonical English VulnClassList names.
var legacyVulnClassValues = map[string]string{
	"注入":     "Injection",
	"未授权访问":  "Unauthorized Access",
	"弱口令":    "Weak Password",
	"任意文件上传": "Arbitrary File Upload",
	"任意文件读取": "Arbitrary File Read",
	"反序列化":   "Deserialization",
	"信息泄露":   "Information Disclosure",
	"权限提升":   "Privilege Escalation",
	"认证绕过":   "Authentication Bypass",
	"逻辑漏洞":   "Business Logic",
	"拒绝服务":   "Denial of Service",
	"中间人劫持":  "MITM",
	"已知漏洞":   "Known Vulnerability",
	"配置错误":   "Misconfiguration",
	"其他":     "Other",
	"기타":     "Other",
}

// migrateBuiltinInterceptRuleNamesToEnglish renames legacy Chinese [内置]
// rows in intercept_rules to English [builtin] names once (idempotent).
func (d *DB) migrateBuiltinInterceptRuleNamesToEnglish() error {
	const flag = "intercept_builtin_names_en_v1"
	if v, _, _ := d.GetSetting(flag); v == "done" {
		return nil
	}
	for oldName, newName := range legacyBuiltinInterceptRuleNames {
		if _, err := d.Exec(`
UPDATE intercept_rules SET name=$2
 WHERE name=$1
   AND NOT EXISTS (SELECT 1 FROM intercept_rules WHERE name=$2)`,
			oldName, newName); err != nil {
			return fmt.Errorf("rename intercept rule %q -> %q: %w", oldName, newName, err)
		}
	}
	return d.SetSetting(flag, "done")
}

// migrateVulnClassesToEnglish converts legacy Chinese/Korean canonical
// vulnclass keys in findings, playbooks, and finding_regressions to English.
func (d *DB) migrateVulnClassesToEnglish() error {
	const flag = "vulnclass_canonical_en_v1"
	if v, _, _ := d.GetSetting(flag); v == "done" {
		return nil
	}
	tables := []string{"findings", "playbooks", "finding_regressions"}
	for _, tbl := range tables {
		for oldVal, newVal := range legacyVulnClassValues {
			q := fmt.Sprintf(`UPDATE %s SET vulnclass=$2 WHERE vulnclass=$1`, tbl)
			if _, err := d.Exec(q, oldVal, newVal); err != nil {
				return fmt.Errorf("migrate %s.vulnclass %q -> %q: %w", tbl, oldVal, newVal, err)
			}
		}
	}
	return d.SetSetting(flag, "done")
}
