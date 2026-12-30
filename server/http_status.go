package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// rejectMalformedActionBody는 「원래 body를 안 읽는 동작 엔드포인트」용: 빈 body와 유효한 임의
// JSON은 통과, 비어 있지 않은데 해석 못 하는 JSON은 400. 아니면 스크립트/프록시가 `{bad`를 보냈을 때
// 엔드포인트가 정상 요청으로 그대로 실행한다.
func rejectMalformedActionBody(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil {
		return false
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	var v any
	if err := dec.Decode(&v); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "요청 본문이 올바른 JSON이 아닙니다")
		return true
	}
	return false
}
