package hosttools

import "testing"

// 목록의 도구는 모두 분류가 있어야 함: 빠지면 「기타」 그룹으로 떨어져 페이지 그룹화가 의미 없음.
// 새 도구 추가 때 이 테스트가 막고 어떤 도구에 분류가 없는지 알려줌.
func TestEveryToolHasCategory(t *testing.T) {
	known := map[Category]bool{
		CatNetwork: true, CatWeb: true, CatDNS: true, CatCred: true,
		CatCode: true, CatPivot: true, CatOOB: true, CatExploit: true,
		CatMaterial: true, CatRuntime: true, CatMiddleware: true, CatMobile: true,
	}
	for _, tool := range catalog {
		if tool.Category == "" {
			t.Errorf("工具 %s 没有分类", tool.Name)
			continue
		}
		if !known[tool.Category] {
			t.Errorf("工具 %s 的分类 %q 不在已知分类集合里", tool.Name, tool.Category)
		}
	}
}

// 분류 순서는 정의된 모든 분류를 덮고 중복 없어야 함 — 페이지가 categoryOrder로 렌더해
// 분류 하나를 빠뜨리면 그 분류의 도구가 영영 안 보임.
func TestCategoryOrderCoversAll(t *testing.T) {
	seen := map[Category]bool{}
	for _, c := range categoryOrder {
		if seen[c] {
			t.Errorf("categoryOrder 里 %q 重复", c)
		}
		seen[c] = true
	}
	for _, c := range []Category{
		CatNetwork, CatWeb, CatDNS, CatCred, CatCode,
		CatPivot, CatOOB, CatExploit, CatMaterial, CatRuntime, CatMiddleware,
	} {
		if !seen[c] {
			t.Errorf("分类 %q 没进 categoryOrder，页面会漏显示", c)
		}
	}
}

// 분류마다 라벨이 있어야 함(페이지가 라벨을 그룹 제목으로 씀).
func TestEveryCategoryHasLabel(t *testing.T) {
	for _, c := range categoryOrder {
		if CategoryLabel(c) == "" || CategoryLabel(c) == "其他" {
			t.Errorf("分类 %q 没有专属标签（拿到的是 %q）", c, CategoryLabel(c))
		}
	}
}

// 분류는 장식이 아님: 목록 도구는 11개 분류에 분산돼야 하며
// 하나에 몰리면 안 됨. 이 단언은 후속자가 분류를 장식 취급하는 것 방지.
func TestCategoriesActuallyPartitionCatalog(t *testing.T) {
	counts := map[Category]int{}
	for _, tool := range catalog {
		counts[tool.Category]++
	}
	if len(counts) < 8 {
		t.Errorf("工具只分布在 %d 个分类里（%v），分类形同虚设", len(counts), counts)
	}
	for _, c := range categoryOrder {
		if counts[c] == 0 {
			t.Errorf("分类 %q 没有任何工具——要么分类错了，要么工具没归类", c)
		}
	}
}
