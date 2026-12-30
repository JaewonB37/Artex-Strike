package db

import "errors"

// ErrRecordNotFound는 “id로 삭제/조회했는데 행이 없는” 경우의 통일 센티널로, HTTP 계층이
// 200(존재하지 않는 id를 삭제)이나 500(업무상 부재를 내부 오류로 취급)이 아니라
// 404로 매핑할 수 있게 한다.
var ErrRecordNotFound = errors.New("기록이 없습니다")

// ErrMCPNameInvalid는 MCP 이름에 허용되지 않는 문자가 있음을 뜻한다(모델 도구 이름에 이어 붙기 때문).
var ErrMCPNameInvalid = errors.New("MCP 이름은 문자, 숫자, 밑줄, 하이픈, 점만 포함할 수 있습니다(도구 이름에 이어 붙으며 최대 64자)")
