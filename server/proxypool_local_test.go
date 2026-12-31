package server

import (
	"context"
	"net"
	"testing"

	"github.com/JaewonB37/Artex-Strike/traffic"
)

type localPortSettings map[string]string

func (s localPortSettings) GetSetting(key string) (string, bool, error) {
	v, ok := s[key]
	return v, ok, nil
}

func TestParseLocalPorts(t *testing.T) {
	got := parseLocalPorts("7897, 7897, abc, 0, 70000, 1080")
	if len(got) != 2 || got[0] != 7897 || got[1] != 1080 {
		t.Fatalf("parseLocalPorts=%v，期望 [7897 1080]", got)
	}
	if got := parseLocalPorts(""); len(got) == 0 {
		t.Fatal("空设置应回退默认端口")
	}
}

func TestAddLocalCandidates(t *testing.T) {
	st := &proxyPoolState{Entries: []traffic.PoolEntry{
		{URL: "http://127.0.0.1:7897", Name: "my-clash", Enabled: false, Weight: 2},
	}}
	cands := []localProxyCandidate{
		{URL: "http://127.0.0.1:7897", Port: 7897, OK: true},
		{URL: "http://127.0.0.1:7890", Port: 7890, OK: false},
		{URL: "http://127.0.0.1:1080", Port: 1080, OK: true},
	}
	added := addLocalCandidates(st, cands, "")
	if added != 2 {
		t.Fatalf("added=%d，期望 2（启用已有 + 新增）", added)
	}
	if len(st.Entries) != 2 {
		t.Fatalf("entries=%d，期望 2", len(st.Entries))
	}
	if !st.Entries[0].Enabled || st.Entries[0].Name != "my-clash" || st.Entries[0].Weight != 2 {
		t.Fatalf("已有条目被覆盖: %+v", st.Entries[0])
	}
	if st.Entries[1].Name != "local-clash-1080" || !st.Entries[1].Enabled {
		t.Fatalf("新增条目异常: %+v", st.Entries[1])
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for _, h := range []string{"127.0.0.1", "localhost", "::1"} {
		if !isLoopbackHost(h) {
			t.Fatalf("%s 应判定为回环", h)
		}
	}
	for _, h := range []string{"10.0.0.1", "example.com", ""} {
		if isLoopbackHost(h) {
			t.Fatalf("%s 不应判定为回环", h)
		}
	}
}

func TestMarkCandidateSource(t *testing.T) {
	cands := []localProxyCandidate{
		{Port: 7897, Source: "clash-port"},
		{Port: 9090, Source: "clash-port"},
	}
	markCandidateSource(cands, 7897, "sing-box-managed")
	if cands[0].Source != "sing-box-managed" || cands[1].Source != "clash-port" {
		t.Fatalf("来源标注异常: %+v", cands)
	}
	markCandidateSource(cands, 0, "ignored")
	if cands[0].Source != "sing-box-managed" || cands[1].Source != "clash-port" {
		t.Fatalf("端口 0 不应改动来源: %+v", cands)
	}
	if got := managedSingboxPort(nil); got != 0 {
		t.Fatalf("nil Manager 的端口=%d，期望 0", got)
	}
}

// 포트가 리스닝 중이지만 이를 통한 외부 접속이 실패할 때 Listening은 true, OK는 false여야 한다——
// 프런트엔드는 이를 근거로 「Clash 미실행」과 「코어는 돌고 있으나 출구 노드 사용 불가」를 구분한다.
func TestDetectLocalProxyCandidatesMarksListening(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	// 반드시 닫혀 있는 포트 1개 + 테스트 리스닝 포트만 탐색한다: 설정에 1을 주어 기본 12개 포트로 인해
	// 테스트가 느려지는 것을 방지한다.
	cands := detectLocalProxyCandidates(
		context.Background(),
		localPortSettings{settingProxyLocalPorts: "1"},
		[]int{port},
		"http://127.0.0.1:9/unreachable",
	)
	var got *localProxyCandidate
	for i := range cands {
		if cands[i].Port == port {
			got = &cands[i]
		}
	}
	if got == nil {
		t.Fatalf("结果里没有端口 %d: %+v", port, cands)
	}
	if !got.Listening {
		t.Fatalf("端口 %d 正在监听，Listening 应为 true: %+v", port, *got)
	}
	if got.OK {
		t.Fatalf("接受后立即关闭的连接不应被判为可用: %+v", *got)
	}
	for _, c := range cands {
		if c.Port == 1 && c.Listening {
			t.Fatalf("端口 1 未监听却标为 listening: %+v", c)
		}
	}
}
