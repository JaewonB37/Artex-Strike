// Package pricing은 내장 모델 참고 가격의 단일 출처다.
//
// 가격은 근사일 뿐이다: 업체별 가격은 버전/채널에 따라 바뀌며 여기 값은 공개 정가의 크기 수준이라,
// 「어느 작업, 어느 profile이 돈을 태우는지」 상대 분포를 보는 용도이며 청구서 정확도를 약속하지 않는다.
// 접두 매칭이며 선언 순서로 적중(specific이 앞, free가 가장 앞 — ":free"가 유료로 처리되지 않게).
package pricing

import "strings"

type ModelPrice struct {
	Prefix string
	In     float64 // USD / 1M input tokens
	Out    float64 // USD / 1M output tokens
}

var modelPrices = []ModelPrice{
	{"free", 0, 0},
	{"claude-opus", 15, 75},
	{"claude-sonnet", 3, 15},
	{"claude-haiku", 0.8, 4},
	{"gpt-4o", 2.5, 10},
	{"gpt-4.1", 2, 8},
	{"gpt-5", 1.25, 10},
	{"o3", 2, 8},
	{"gemini-2.5-pro", 1.25, 10},
	{"gemini-2.5-flash", 0.3, 2.5},
	{"deepseek", 0.27, 1.1},
	{"glm", 0.6, 2},
	{"qwen", 0.4, 1.2},
	{"kimi", 0.6, 2.5},
	{"nemotron", 0, 0},
	{"llama", 0.2, 0.6},
}

// Estimate는 모델 이름으로 USD 비용을 추정한다. known=false는 모델이 가격표에 없다는 뜻이며
// 비용은 0으로 계산하고 호출 측은 모델 이름을 사용자에게 알려야 한다(조용히 틀리게 계산하지 않음).
func Estimate(model string, inTok, outTok int64) (usd float64, known bool) {
	m := strings.ToLower(model)
	for _, p := range modelPrices {
		if strings.Contains(m, p.Prefix) {
			return (float64(inTok)*p.In + float64(outTok)*p.Out) / 1e6, true
		}
	}
	return 0, false
}

// Table은 내장 가격 사본을 반환한다(평가 보고서 표시용).
func Table() []ModelPrice {
	out := make([]ModelPrice, len(modelPrices))
	copy(out, modelPrices)
	return out
}
