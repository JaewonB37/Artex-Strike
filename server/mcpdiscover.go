package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Autumn-27/norma/mcp"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/mcphttp"
)

// mcpHealthCheckTimeout은 MCP 하나의 시작/수동 건강 검사 상한. 첫 npx 패키지 받기가 느릴 수 있어
// (운영 실측 browser MCP 콜드 스타트 26s) 30s는 오보. 45s는 수동 refresh 상한과 같고,
// 동시에 나쁜 서버 여럿이 직렬이어도 기동 자체 검사를 무한정 끌지 않는다.
const mcpHealthCheckTimeout = 90 * time.Second

// mcpClient is the shared surface of a connected MCP server (stdio, Streamable HTTP,
// or legacy SSE),
// so tools/list and cleanup are handled uniformly regardless of transport.
type mcpClient interface {
	Tools(context.Context) ([]actool.CoreTool, error)
	Close() error
}

// connectMCP dials one MCP server per its transport. Callers must Close the client.
func connectMCP(ctx context.Context, m *db.MCPServer) (mcpClient, error) {
	switch m.Transport {
	case "stdio":
		if m.Command == "" {
			return nil, fmt.Errorf("stdio 전송에 명령이 없습니다")
		}
		// 명령이 없는 것이 가장 흔한 실패 원인이므로 맨 exec error가 아닌 조치 가능한 안내를 준다.
		if _, err := exec.LookPath(m.Command); err != nil {
			return nil, fmt.Errorf("명령 %q이(가) PATH에 없습니다(%v): 설치하거나 「MCP」 페이지에서 이 서버를 비활성화하세요", m.Command, err)
		}
		return mcp.NewStdioClient(ctx, m.Name, m.Command, jsonStrMap(m.Env), jsonStrSlice(m.Args)...)
	case "http":
		if m.URL == "" {
			return nil, fmt.Errorf("http 전송에 URL이 없습니다")
		}
		// env map doubles as HTTP headers (e.g. Authorization).
		return mcphttp.New(ctx, m.Name, m.URL, jsonStrMap(m.Env), m.Insecure)
	case "sse":
		if m.URL == "" {
			return nil, fmt.Errorf("sse 전송에 URL이 없습니다")
		}
		return mcphttp.NewSSE(ctx, m.Name, m.URL, jsonStrMap(m.Env), m.Insecure)
	default:
		return nil, fmt.Errorf("알 수 없는 전송 방식 %q", m.Transport)
	}
}

// discoverAndCacheMCP connects to one MCP, lists its tools, and persists the tool
// names to mcp_tools_cache so the UI shows them without a live connection.
func (s *Server) discoverAndCacheMCP(ctx context.Context, m *db.MCPServer) error {
	start := time.Now()
	cl, err := connectMCP(ctx, m)
	if err != nil {
		s.recordMCPHealth(m, false, start, err)
		return err
	}
	defer cl.Close()
	ts, err := cl.Tools(ctx)
	if err != nil {
		s.recordMCPHealth(m, false, start, err)
		return err
	}
	tools := make([]db.MCPTool, 0, len(ts))
	for _, t := range ts {
		tools = append(tools, db.MCPTool{Name: t.Name(), Description: t.Description()})
	}
	if err := s.m.pg.SaveMCPTools(m.ID, tools); err != nil {
		// 도구 캐시 DB 저장 실패는 연결 실패가 아니다: MCP는 이미 붙었고 tools/list도 성공.
		// 건강 실패로 기록하면 순수 저장소 흔들림이 10분 차단을 발동한다(v0.9.90).
		log.Printf("[mcp] %s 도구 캐시 쓰기 실패(연결 정상, 차단 안 함): %v", m.Name, err)
	}
	hash, suspicious := mcpToolsFingerprint(tools)
	changed := m.ToolsHash != "" && m.ToolsHash != hash
	if err := s.m.pg.SaveMCPToolsFingerprint(m.ID, hash, suspicious, changed); err != nil {
		log.Printf("[mcp] %s 도구 지문 쓰기 실패: %v", m.Name, err)
	}
	if changed {
		log.Printf("[mcp] %s 도구 설명이 지난 발견과 비교해 변경됨(업그레이드 또는 rug-pull 의심): %s -> %s",
			m.Name, clipMCPHash(m.ToolsHash), clipMCPHash(hash))
	}
	if suspicious > 0 {
		log.Printf("[mcp] %s 도구 설명 %d개가 프롬프트 인젝션 화법과 일치, 수동 확인 필요(자동 실행 안 함)", m.Name, suspicious)
	}
	s.recordMCPHealth(m, true, start, nil, len(tools))
	log.Printf("[mcp] %s 헬스 체크 통과: 도구 %d개, %dms", m.Name, len(tools), time.Since(start).Milliseconds())
	return nil
}

// mcpToolsFingerprint는 도구 설명의 안정 지문을 계산하고 주입 문구에 걸린 도구 수를 센다.
// 정렬 후 이어붙여 순서 변화가 결과에 영향 없게 하며, tools 캐시의 name/description만 덮음.
func mcpToolsFingerprint(tools []db.MCPTool) (string, int) {
	entries := make([]string, 0, len(tools))
	suspicious := 0
	for _, t := range tools {
		if agent.ScanUntrustedText(t.Name+"\n"+t.Description) >= 0 {
			suspicious++
		}
		entries = append(entries, t.Name+"\x00"+t.Description)
	}
	sort.Strings(entries)
	sum := sha256.Sum256([]byte(strings.Join(entries, "\x01")))
	return hex.EncodeToString(sum[:]), suspicious
}

func clipMCPHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// recordMCPHealth persists one check result (best-effort) and updates the
// in-memory failure cooldown so agent runs don't immediately re-dial a server
// that just failed at startup.
func (s *Server) recordMCPHealth(m *db.MCPServer, ok bool, start time.Time, cause error, toolCount ...int) {
	if s == nil || s.m == nil || s.m.pg == nil || m == nil || m.ID == 0 {
		return
	}
	latency := time.Since(start)
	msg := ""
	if ok {
		clearMCPFailure(m.Name)
	} else {
		msg = redactMCPError(m, cause)
		markMCPFailed(m.Name, 10*time.Minute)
	}
	n := 0
	if len(toolCount) > 0 {
		n = toolCount[0]
	}
	if err := s.m.pg.SaveMCPHealth(m.ID, ok, latency, msg, n); err != nil {
		log.Printf("[mcp] %s 헬스 결과 쓰기 실패: %v", m.Name, err)
	}
}

var (
	// URL의 userinfo와 query에 token이 있을 수 있어 오류 메시지를 DB/UI에 넣기 전에 일괄 마스킹.
	mcpURLUserInfoRe = regexp.MustCompile(`(?i)(https?://)[^/\s@]+@`)
	mcpURLQueryRe    = regexp.MustCompile(`\?[^\s"']+`)
)

// redactMCPError makes an MCP error safe to persist and show in the UI:
//   - env values (API keys / headers) are replaced with ***;
//   - URL userinfo and query strings are stripped;
//   - newlines collapsed and the result capped at 500 runes.
func redactMCPError(m *db.MCPServer, cause error) string {
	if cause == nil {
		return ""
	}
	msg := cause.Error()
	if m != nil {
		for _, v := range jsonStrMap(m.Env) {
			if len(v) >= 6 {
				msg = strings.ReplaceAll(msg, v, "***")
			}
		}
	}
	msg = mcpURLUserInfoRe.ReplaceAllString(msg, "${1}***@")
	msg = mcpURLQueryRe.ReplaceAllString(msg, "?***")
	msg = strings.Join(strings.Fields(msg), " ")
	if msg == "" {
		msg = "연결 실패(오류 상세 없음)"
	}
	r := []rune(msg)
	if len(r) > 500 {
		msg = string(r[:500]) + "…"
	}
	return msg
}

// checkMCPHealthOnStartup verifies every enabled MCP, not just those with an
// empty tool cache (v0.4.107). A stale cache previously made a dead server look
// healthy forever; now startup records last_ok/last_error/latency/tool_count so
// the UI can show it. Sequential by design: never spawn many stdio servers at
// once. Best-effort and async — startup never blocks on it.
func (s *Server) checkMCPHealthOnStartup() {
	servers, err := s.m.pg.ListMCP()
	if err != nil {
		log.Printf("[mcp] 헬스 체크 시작: 목록 읽기 실패: %v", err)
		return
	}
	for _, m := range servers {
		if !m.Enabled {
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, mcpHealthCheckTimeout)
		if err := s.discoverAndCacheMCP(ctx, m); err != nil {
			log.Printf("[mcp] 헬스 체크 시작 %s 실패: %v", m.Name, err)
		}
		cancel()
	}
}
