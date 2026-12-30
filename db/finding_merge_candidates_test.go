package db

import "testing"

// 의미 후보의 제목 유사도(7묶음 A9, 내부판 v0.12.71 장점): ASCII 단어 + CJK bigram의
// 보수적 Jaccard — 「중복 의심」 안내에만 쓰고 자동 병합에 안 참여, 문턱은 부족해도 남용 안 함.

func TestFindingTitleTokens(t *testing.T) {
	// ASCII 단어(≥2자) + CJK bigram. 한 글자 단어는 버림.
	toks := findingTitleTokens("Laravel APP_DEBUG DebugMode 泄露")
	if _, ok := toks["laravel"]; !ok {
		t.Fatal("应含小写化的 ASCII 词 laravel")
	}
	if _, ok := toks["app_debug"]; !ok {
		t.Fatal("应保留下划线词 app_debug")
	}
	if _, ok := toks["泄露"]; !ok {
		t.Fatal("应含 CJK bigram 泄露")
	}
	// 한 글자 ASCII 단어("a" 등)는 token 집합에 안 들어감.
	toks2 := findingTitleTokens("a b SQLi")
	if len(toks2) != 1 {
		t.Fatalf("单字符词应被丢弃，tokens=%v", toks2)
	}
	if findingTitleTokens("") == nil || len(findingTitleTokens("")) != 0 {
		t.Fatal("空串应返回空集")
	}
}

func TestFindingTitleJaccard(t *testing.T) {
	a := findingTitleTokens("Laravel APP_DEBUG 泄露")
	same := findingTitleTokens("laravel app_debug 泄露")
	if findingTitleJaccard(a, same) < 0.99 {
		t.Fatal("同标题不同大小写应全等")
	}
	b := findingTitleTokens("Struts2 OGNL RCE")
	if findingTitleJaccard(a, b) != 0 {
		t.Fatal("完全无交集的标题相似度应为 0")
	}
	// 부분 중첩: 「백엔드 미인증」을 공유하는 제목 둘은 0.18 문턱(의미 후보 판정선)을 넘어야 함.
	c := findingTitleTokens("后台未授权访问")
	d := findingTitleTokens("管理后台未授权导致越权")
	if got := findingTitleJaccard(c, d); got < 0.18 {
		t.Fatalf("共享「未授权/后台」的标题相似度 %v 应≥0.18", got)
	}
	if findingTitleJaccard(findingTitleTokens(""), a) != 0 {
		t.Fatal("空集相似度应为 0")
	}
}

func TestInt64SlicesOverlap(t *testing.T) {
	if int64SlicesOverlap(nil, []int64{1}) {
		t.Fatal("空集不相交")
	}
	if !int64SlicesOverlap([]int64{1, 2}, []int64{3, 2}) {
		t.Fatal("应识别共享元素 2")
	}
	if int64SlicesOverlap([]int64{1, 2}, []int64{3, 4}) {
		t.Fatal("无共享元素不应误报")
	}
}
