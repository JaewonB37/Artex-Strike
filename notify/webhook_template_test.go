package notify

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// 이 파일은 범용 Webhook 템플릿의 **능력 경계**를 잠금.
//
// 패키지 전체에서 「사용자가 준 문자열이 코드로 평가되는」 유일한 곳이라 할 수 있는 것과
// 할 수 없는 것을 명확히 하고 테스트로 고정 — 아니면 나중에 누가 템플릿 컨텍스트에
// 메서드를 더하거나 FuncMap에 readFile을 더해 능력 면이 조용히 넓어지고 diff는
// 무해한 작은 함수로만 보임.

// TestTemplateContextHasNoMethods가 가장 중요.
//
// text/template은 export 메서드를 호출함({{.Foo}}는 필드도 메서드도 가능). 그래서 템플릿 컨텍스트가
// export 메서드 있는 **어떤** 유형에 닿으면 그 메서드를 템플릿 작성자에게 노출.
// 이 기능의 컨텍스트는 일부러 순수 데이터(export 필드만, 메서드 0).
//
// 이 항목이 실패하면: 누가 webhookTemplateData / webhookItem에 메서드를 추가.
// 허용을 정하기 전에 그 메서드로 템플릿이 노출하고 싶지 않은 것을 읽을 수 있는지 먼저 생각.
func TestTemplateContextHasNoMethods(t *testing.T) {
	for _, v := range []any{webhookTemplateData{}, webhookItem{}} {
		typ := reflect.TypeOf(v)
		if n := typ.NumMethod(); n != 0 {
			var names []string
			for i := 0; i < n; i++ {
				names = append(names, typ.Method(i).Name)
			}
			t.Fatalf("%s 暴露了 %d 个方法（%s）：text/template 可以调用它们，"+
				"等于把这些方法的能力开放给了模板作者", typ.Name(), n, strings.Join(names, ", "))
		}
	}
}

// TestTemplateFuncsAreMinimal은 템플릿에 노출하는 함수 집합을 잠금.
//
// FuncMap의 함수 하나가 능력 하나. 지금은 json / jsons뿐이며 값을 JSON 조각으로 직렬화 —
// 파일 읽기, 요청 전송, 명령 실행 불가.
func TestTemplateFuncsAreMinimal(t *testing.T) {
	var got []string
	for name := range webhookTemplateFuncs {
		got = append(got, name)
	}
	sort.Strings(got)
	want := []string{"json", "jsons"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("模板函数集合变了：得到 %v，期望 %v。新增函数前请确认它不会扩大能力面"+
			"（不能读写文件、不能发起网络请求、不能执行命令）", got, want)
	}
}

// TestTemplateCannotReachUnknownData는 템플릿의 범위 밖 접근을 덮음:
// 없는 것에 접근하면 뭔가 재표시하지 말고 실패해야 하며 실패 메시지가 내부 데이터를 담으면 안 됨.
func TestTemplateCannotReachUnknownData(t *testing.T) {
	_, err := renderWebhookBody(`{"x": {{.Environment}}, "y": {{.Env}}}`, singleMsg())
	if err == nil {
		t.Fatal("访问不存在的字段应报错")
	}
	// 오류에 템플릿 컨텍스트의 진짜 내용(취약점 제목/요약)이 나오면 안 됨.
	for _, leak := range []string{"SQL注入", "参数 id"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("模板错误泄露了消息内容 %q: %v", leak, err)
		}
	}
}

// TestTemplateRenderFailsPermanently 템플릿 오류는 설정 오류라 재시도로 안 낫음.
// 재시도 가능으로 판정하면 나쁜 템플릿 하나가 전달마다 세 번 헛되이 백오프.
func TestTemplateRenderFailsPermanently(t *testing.T) {
	cfg := map[string]any{
		"url":           "https://example.com/hook",
		"body_template": `{{.Items.`,
	}
	if err := (webhookChannel{}).Validate(cfg); err == nil {
		t.Fatal("模板语法错误应在保存时就被拦下")
	}
	// 검증을 우회해 직접 전달해도 반복 재시도가 아니라 영구 실패 판정이어야 함.
	_, err := (webhookChannel{}).Send(context.Background(), cfg, singleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("坏模板应判永久失败，得到 %v", err)
	}
}

// TestTemplateCanOnlyProduceJSON은 「템플릿 렌더 결과는 합법 JSON」 제약을 덮음.
// 「템플릿으로 순수 텍스트를 만들어 다른 프로토콜을 발동」하는 용법도 함께 막음.
func TestTemplateCanOnlyProduceJSON(t *testing.T) {
	// 합법 템플릿은 통과.
	ok := map[string]any{"url": "https://example.com/hook", "body_template": `{"t":{{json .Title}}}`}
	if err := (webhookChannel{}).Validate(ok); err != nil {
		t.Fatalf("合法模板应通过校验: %v", err)
	}
	// JSON 아닌 것이 렌더되면 거부해야 함(그대로 보내지 않음).
	bad := map[string]any{"url": "http://127.0.0.1:1/hook", "body_template": `not json {{.Count}}`}
	_, err := (webhookChannel{}).Send(context.Background(), bad, singleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("渲染出非 JSON 应判永久失败，得到 %v", err)
	}
	if !strings.Contains(err.Error(), "올바른 JSON") {
		t.Errorf("错误信息应说明是 JSON 问题，得到 %v", err)
	}
}
