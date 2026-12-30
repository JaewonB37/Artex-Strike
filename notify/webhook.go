package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"text/template"
	"time"
)

// webhookChannel은 일반 Webhook 어댑터다: 사용자가 URL, 메서드, 요청 헤더, JSON 템플릿을 정한다.
// 덕분에 Slack / Mattermost / Discord / 자체 시스템마다 구현을 만들 필요가 없다 —
// 설정 가능한 템플릿 하나로 덮인다.
type webhookChannel struct{}

func (webhookChannel) Kind() string { return KindWebhook }

// 일반 Webhook에는 공식 제한이 없어 0(기본 제한 없음)을 반환하며 사용자가 상대 능력에 맞춰 정한다.
func (webhookChannel) DefaultRatePerMin() int { return 0 }

// url과 headers를 마스킹: 대상 주소에 token이 자주 있고 사용자 정의 헤더에는 보통 인증 자격 증명이 있어
// 둘 다 API 응답에 나타나므로 막아야 한다.
// 대가는 헤더 하나만 바꾸려 해도 전체 헤더를 다시 입력해야 하는 것이다(마스킹 값은 「원래 값 유지」로 해석) —
// 의도적 선택이다: 자격 증명을 브라우저에 돌려주느니 한 번 더 입력하는 편이 낫다.
func (webhookChannel) SecretKeys() []string { return []string{"url", "headers"} }

// 목적지는 url. url을 바꾸면 headers를 다시 명시해야 한다 — 아니면 원래 Authorization 헤더가
// 새 주소로 그대로 나가며, 이것이 마스킹 우회의 주 경로다.
func (webhookChannel) DestinationKeys() []string { return []string{"url"} }

// webhookDefaultTemplate은 템플릿을 안 채웠을 때의 대비 요청 본문: 평범한 JSON 구조로
// 「JSON 하나 받아 저장」하는 대부분의 자체 수신기를 덮는다.
const webhookDefaultTemplate = `{
  "title": {{json .Title}},
  "batch": {{.Batch}},
  "count": {{.Count}},
  "items": [
{{- range $i, $it := .Items}}
{{- if $i}},{{end}}
    {
      "finding_id": {{$it.FindingID}},
      "name": {{json $it.Name}},
      "vulnclass": {{json $it.VulnClass}},
      "severity": {{json $it.Severity}},
      "summary": {{json $it.Summary}},
      "assets": {{json $it.Assets}},
      "detail_url": {{json $it.DetailURL}}
    }
{{- end}}
  ]
}`

// webhookTemplateData는 사용자 템플릿에 노출하는 컨텍스트.
type webhookTemplateData struct {
	Title   string
	Batch   bool
	Count   int
	Items   []webhookItem
	HomeURL string
	// SentAt은 이번 전달 시각(RFC3339)이며 수신 쪽 기록용.
	SentAt string
}

type webhookItem struct {
	FindingID     int64
	Name          string
	VulnClass     string
	Severity      string
	SeverityLabel string
	Summary       string
	Assets        []string
	DetailURL     string
	FromStatus    string
	ToStatus      string
	// StatusLabel은 상태 변경의 읽기용 설명(「처리 대기 → 수정됨」 등). 상태 변경이 아니면 빈 값.
	StatusLabel string
}

func (webhookChannel) Validate(cfg map[string]any) error {
	raw := cfgString(cfg, "url")
	if raw == "" {
		return errors.New("대상 URL이 없습니다")
	}
	if err := validateHTTPURL(raw); err != nil {
		return fmt.Errorf("대상 URL이 잘못되었습니다: %w", err)
	}
	if m := strings.ToUpper(cfgString(cfg, "method")); m != "" && m != http.MethodGet && m != http.MethodPost && m != http.MethodPut && m != http.MethodPatch {
		return fmt.Errorf("지원되지 않는 메서드 %s(GET/POST/PUT/PATCH 사용 가능)", m)
	}
	if tpl := cfgString(cfg, "body_template"); tpl != "" {
		if _, err := parseWebhookTemplate(tpl); err != nil {
			return fmt.Errorf("요청 본문 템플릿 문법 오류: %w", err)
		}
	}
	return nil
}

func (c webhookChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	method := strings.ToUpper(cfgString(cfg, "method"))
	if method == "" {
		method = http.MethodPost
	}

	// GET은 요청 body가 없다: 내용을 query에 넣는 것은 템플릿 능력 밖이고 GET 의미에도 맞지 않아,
	// GET은 「걸리면 훅 실행」류 수신기에만 맞다.
	var payload any
	if method != http.MethodGet {
		body, err := renderWebhookBody(cfgString(cfg, "body_template"), m)
		if err != nil {
			return 0, Permanent(err)
		}
		// 템플릿 렌더 결과는 문자열 JSON이라 json.RawMessage로 바꿔 그대로 보낸다.
		// 이중 이스케이프로 사용자가 만든 구조가 JSON 문자열 하나에 감싸지는 것을 피한다.
		if !json.Valid([]byte(body)) {
			return 0, Permanent(errors.New("요청 본문 템플릿 렌더링 결과가 올바른 JSON이 아닙니다"))
		}
		payload = json.RawMessage(body)
	}

	headers := cfgMap(cfg, "headers")
	if ct := cfgString(cfg, "content_type"); ct != "" {
		// 덮어쓰기를 허용하되 headers 뒤에 적용해 명시 설정이 우선하게 한다.
		if headers == nil {
			headers = map[string]string{}
		}
		headers["Content-Type"] = ct
	}
	if _, err := doJSON(ctx, method, cfgString(cfg, "url"), headers, payload); err != nil {
		return 0, err
	}
	// 일반 Webhook은 본문을 자르지 않아(수신 쪽은 사용자 자신의 서비스이며 크기는 body_template이 정함)
	// 배치 전체를 전달로 친다.
	return len(m.Items), nil
}

// renderWebhookBody는 사용자 템플릿(또는 기본 템플릿)으로 요청 본문을 렌더한다.
func renderWebhookBody(tpl string, m Message) (string, error) {
	if strings.TrimSpace(tpl) == "" {
		tpl = webhookDefaultTemplate
	}
	t, err := parseWebhookTemplate(tpl)
	if err != nil {
		return "", fmt.Errorf("요청 본문 템플릿 문법 오류: %w", err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, newWebhookTemplateData(m)); err != nil {
		return "", fmt.Errorf("요청 본문 템플릿 렌더링 실패: %w", err)
	}
	return buf.String(), nil
}

// parseWebhookTemplate은 템플릿을 해석한다.
//
// missingkey=zero는 없는 map 키를 오류 대신 영값으로 렌더한다 — 이 파일의 컨텍스트는 구조체라
// 주된 효과는 .Items가 비어도 range가 오류를 안 내는 것이다. 정말 막아야 할 것은 .Items가 nil인 경우다.
func parseWebhookTemplate(tpl string) (*template.Template, error) {
	return template.New("body").Funcs(webhookTemplateFuncs).Option("missingkey=zero").Parse(tpl)
}

// webhookTemplateFuncs는 템플릿에 노출하는 보조 함수.
var webhookTemplateFuncs = template.FuncMap{
	// json은 임의 값을 JSON으로 직렬화한다.
	//
	// 덤이 아니라 필수다: 없으면 사용자는 {{.Title}}을 직접 보간할 수밖에 없고, 취약점 제목에 따옴표나
	// 줄바꿈이 하나라도 있으면 요청 본문 전체가 유효한 JSON이 아니게 된다 — 수신 쪽이 거부하고 오류는
	// 「JSON 해석 실패」라 제목의 따옴표 때문이라고는 전혀 연상되지 않는다.
	"json": func(v any) (string, error) {
		raw, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		return string(raw), nil
	},
	// jsons는 JSON 조각을 다른 JSON 문자열 값 안에 넣을 때 쓴다(문자열 이스케이프 한 겹).
	"jsons": func(v any) (string, error) {
		raw, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		quoted, err := json.Marshal(string(raw))
		if err != nil {
			return "", err
		}
		// 바깥 따옴표를 뗀다: 따옴표를 붙일지는 호출 측이 정한다.
		return string(quoted[1 : len(quoted)-1]), nil
	},
}

func newWebhookTemplateData(m Message) webhookTemplateData {
	d := webhookTemplateData{
		Title:   markdownTitle(m),
		Batch:   m.Batch,
		Count:   len(m.Items),
		HomeURL: m.HomeURL,
		SentAt:  time.Now().Format(time.RFC3339),
		Items:   make([]webhookItem, 0, len(m.Items)),
	}
	for _, it := range m.Items {
		wi := webhookItem{
			FindingID:     it.FindingID,
			Name:          it.Name,
			VulnClass:     it.VulnClass,
			Severity:      it.Severity,
			SeverityLabel: SeverityLabel(it.Severity),
			Summary:       it.Summary,
			Assets:        append([]string{}, it.Assets...),
			DetailURL:     it.DetailURL,
			FromStatus:    it.FromStatus,
			ToStatus:      it.ToStatus,
		}
		if it.IsStatusChange() {
			wi.StatusLabel = StatusLabel(it.FromStatus) + " → " + StatusLabel(it.ToStatus)
		}
		d.Items = append(d.Items, wi)
	}
	return d
}
