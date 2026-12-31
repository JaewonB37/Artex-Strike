package hostd

import (
	"runtime"
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/hosttools"
)

// 프로젝트마다 release 자산 명명이 극히 제각각(아키텍처가 앞/뒤, 버전에 v 유무,
// 확장자 .zip/.tar.gz/.gz, 아키텍처 이름 amd64/x86_64/x86/x64 네 가지).
// 템플릿을 잘못 조립하면 「원클릭 설치」 다운로드가 404이고 사용자는 설치 실패만 봄.
//
// 여기 단언 값은 2026-10에 GitHub API로 실측한 진짜 자산 이름.
func TestAssetURLMatchesRealReleaseNames(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("기대값이 amd64 자산 이름이라 amd64에서만 비교한다")
	}
	cases := []struct {
		id   string
		tag  string
		want string
	}{
		{
			"nuclei", "v3.4.10",
			"https://github.com/projectdiscovery/nuclei/releases/download/v3.4.10/nuclei_3.4.10_linux_amd64.zip",
		},
		{
			"gitleaks", "v8.30.1",
			"https://github.com/gitleaks/gitleaks/releases/download/v8.30.1/gitleaks_8.30.1_linux_x64.tar.gz",
		},
		{
			"chisel", "v1.12.0",
			"https://github.com/jpillora/chisel/releases/download/v1.12.0/chisel_1.12.0_linux_amd64.gz",
		},
		{
			// amass의 자산 이름에는 버전 번호 없음
			"amass", "v5.1.1",
			"https://github.com/OWASP/Amass/releases/download/v5.1.1/amass_linux_amd64.tar.gz",
		},
		{
			// dalfox는 v 접두, 아키텍처는 x86_64
			"dalfox", "v3.2.4",
			"https://github.com/hahwul/dalfox/releases/download/v3.2.4/dalfox-v3.2.4-linux-x86_64.tar.gz",
		},
		{
			// feroxbuster는 아키텍처가 앞
			"feroxbuster", "v2.13.1",
			"https://github.com/epi052/feroxbuster/releases/download/v2.13.1/x86_64-linux-feroxbuster.zip",
		},
		{
			"notify", "v1.0.7",
			"https://github.com/projectdiscovery/notify/releases/download/v1.0.7/notify_1.0.7_linux_amd64.zip",
		},
		{
			"interactsh-client", "v1.4.1",
			"https://github.com/projectdiscovery/interactsh/releases/download/v1.4.1/interactsh-client_1.4.1_linux_amd64.zip",
		},
	}
	for _, c := range cases {
		tool, ok := hosttools.Lookup(c.id)
		if !ok {
			t.Errorf("%s 不在 catalog 里", c.id)
			continue
		}
		tmpl := strings.Split(tool.AssetTmpl, "||")[0] // 여러 후보는 첫 후보로 검증
		got := GitHubAssetURL(tool, tmpl, c.tag)
		if got != c.want {
			t.Errorf("%s URL 不对:\n  得到 %s\n  期望 %s", c.id, got, c.want)
		}
	}
}

// 템플릿에 미구현 자리표시가 있으면 안 됨 — 조립하면 리터럴 "{archX}"가 붙어 다운로드가 반드시 404.
func TestNoUnknownPlaceholdersInTemplates(t *testing.T) {
	known := map[string]bool{
		"{ver}": true, "{verv}": true,
		"{arch}": true, "{arch2}": true, "{arch3}": true, "{arch4}": true, "{arch5}": true,
	}
	for _, tool := range hosttools.Catalog() {
		if tool.Kind != hosttools.KindGitHub {
			continue
		}
		for _, seg := range strings.Split(tool.AssetTmpl, "{")[1:] {
			end := strings.Index(seg, "}")
			if end < 0 {
				t.Errorf("%s 的模板 %q 里有未闭合的占位符", tool.Name, tool.AssetTmpl)
				continue
			}
			ph := "{" + seg[:end] + "}"
			if !known[ph] {
				t.Errorf("%s 的模板 %q 用了未知占位符 %s", tool.Name, tool.AssetTmpl, ph)
			}
		}
	}
}

// 모든 GitHub 레시피에는 Repo와 자산 템플릿이 있어야 함. 아니면 설치 불가.
func TestGitHubRecipesAreComplete(t *testing.T) {
	for _, tool := range hosttools.Catalog() {
		if tool.Kind != hosttools.KindGitHub {
			continue
		}
		if tool.Repo == "" {
			t.Errorf("%s 缺 Repo", tool.Name)
		}
		if tool.AssetTmpl == "" {
			t.Errorf("%s 缺 AssetTmpl", tool.Name)
		}
		if tool.Bin == "" {
			t.Errorf("%s 缺 Bin", tool.Name)
		}
	}
}
