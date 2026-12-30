package vulnintel

import (
	"fmt"
	"strconv"
	"strings"
)

// semver 구간 판정: GHSA의 `vulnerable_version_range` 표현식과 대상 버전을 비교.
//
// ## 라이브러리 대신 직접 쓴 이유
//
// 1) 호스트 환경에 semver 도구 체인이 있다는 보장이 없음(agent가 도는 최소 이미지);
// 2) 표현식 형태가 실은 좁음: GHSA는 쉼표로 구분한 AND 조건만 쓰며 각 항은
//    `<op> <version>`(op ∈ {<, <=, >, >=, =}), `||` 분리도 **없고**
//    `^`/`~` 범위 축약도 **없음**(실측 GitHub 데이터는 모두 명시 경계).
// 3) 판정 오류의 대가가 비대칭: **「영향 없음」 오판은 모델이 취약점을 바로 건너뜀** —
//    새 공개 CVE를 가장 잃기 쉬운 지점. 그래서 확신이 없으면 일괄 「영향 가능」.
//
// ## 보수 전략
//
// - 대상 버전을 해석 못 함(접미 있는 프리릴리스, 사용자 정의 버전 번호) → **영향 없음** 판정은 틀리고
//   「영향 가능」이 옳음. 그래서 해석 실패 → Affected=true, Reason에 「해석 불가」 명시.
// - 구간 표현식에 모르는 연산자 → 역시 Affected=true(보수).
// - 구간이 빔(GHSA가 패키지는 줬지만 구간 없음) → Affected=true + 「GHSA가 구간을 안 줌」 명확히 설명.

// semverRange는 해석한 버전 제약 하나.
type semverRange struct {
	// Op는 비교 연산자: < <= > >= =.
	Op string
	// Ver는 비교 대상 버전.
	Ver semver
	// Raw는 원문(오류 설명용).
	Raw string
}

// semver는 비교 가능한 버전 번호.
type semver struct {
	Major, Minor, Patch int
	// Pre는 프리릴리스 식별자(1.0.0-alpha → "alpha"). 빈 값 = 정식판.
	Pre string
	// Valid가 false면 해석 실패.
	Valid bool
	// Comparable이 false면 「해석은 됐지만 안정판과 크기 비교하면 안 됨」.
	//
	// 예: 8.3.1-dev-build, 1.0.0-SNAPSHOT, 2.0.0-patch1 — **개발/빌드
	// 버전**이라 버전 번호 자체가 불안정(다음 빌드도 8.3.1-dev-build일 수 있지만 내용은 다름).
	// GHSA의 「< 3.10.0」과 크기를 비교하면 **가짜 결론**.
	//
	// 판정 오류 방향이 비대칭: 「영향 없음」 오판은 모델이 취약점을 바로 건너뛰므로 이 경우는
	// 일괄 「영향 가능」으로 처리.
	Comparable bool
}

// parseSemver는 버전 번호를 해석.
//
// 지원: `1`, `1.2`, `1.2.3`, `1.2.3-alpha.1`, `v1.2.3`, `1.2.3-rc1`.
// 앞 3구간의 숫자만 취하고 뒤는 무시(PHP의 8.3.1, .NET의 4.8.1에 충분).
func parseSemver(s string) semver {
	v := semver{}
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return v
	}
	// 프리릴리스: - 뒤 부분을 분리.
	pre := ""
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	nums := make([]int, 0, 3)
	for _, p := range parts {
		if len(nums) >= 3 {
			break
		}
		// 구간에 숫자가 아닌 접미(8.3.1RC1)가 있을 수 있음 — 숫자 접두만 취함.
		digits := leadingDigits(p)
		if digits == "" {
			break
		}
		n, err := strconv.Atoi(digits)
		if err != nil {
			break
		}
		nums = append(nums, n)
	}
	if len(nums) == 0 {
		return v
	}
	v.Major = nums[0]
	if len(nums) > 1 {
		v.Minor = nums[1]
	}
	if len(nums) > 2 {
		v.Patch = nums[2]
	}
	v.Pre = pre
	v.Valid = true
	// 프리릴리스/개발 접미 → 해석은 됐지만 비교 불가(semver.Comparable 설명 참조).
	v.Comparable = isComparablePre(pre)
	return v
}

// isComparablePre는 프리릴리스 식별자가 안정판과 크기 비교 가능한지 판단.
//
// 규격의 프리릴리스(alpha/beta/rc)는 **확정된 순서**가 있어(1.0.0-alpha < 1.0.0)
// 비교 가능. 개발/빌드 식별자(dev, snapshot, build, rc1, patch1…)는 그런 보장이 없어 —
// 버전 번호가 불안정하면 비교 결론이 가짜.
func isComparablePre(pre string) bool {
	if pre == "" {
		return true
	}
	p := strings.ToLower(pre)
	for _, marker := range []string{"dev", "snapshot", "build", "nightly", "git", "dirty", "local", "patch"} {
		if strings.Contains(p, marker) {
			return false
		}
	}
	// 규격 프리릴리스: alpha / beta / rc(숫자 접미 가능).
	normalized := strings.TrimRight(p, "0123456789")
	switch normalized {
	case "alpha", "beta", "rc", "pre", "preview":
		return true
	}
	// 못 알아보는 형태 → 비교 불가(보수).
	return false
}

// leadingDigits는 한 구간 앞의 연속 숫자를 취함.
func leadingDigits(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return s[:i]
		}
	}
	return s
}

// compareSemver는 두 버전을 비교: -1 / 0 / 1.
//
// 프리릴리스는 같은 번호의 정식판보다 **작음**(semver 규격: 1.0.0-alpha < 1.0.0).
func compareSemver(a, b semver) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	}
	switch {
	case a.Pre == "" && b.Pre == "":
		return 0
	case a.Pre == "":
		return 1 // 정식판 > 프리릴리스
	case b.Pre == "":
		return -1
	case a.Pre < b.Pre:
		return -1
	case a.Pre > b.Pre:
		return 1
	}
	return 0
}

// String은 버전을 문자열로 복원(CPE 구간 열에 쓰기 위함).
//
// 「세 구간까지 0 채움」 형태로 복원(1 → 1.0.0). VersionInRange의
// cmpVersions가 구간별 비교라 구간 수가 달라도 결과에 영향 없지만 세 구간을 다 쓰면 표시가 편함.
func (v semver) String() string {
	if !v.Valid {
		return ""
	}
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

// ParseGhsaRange는 GHSA의 버전 구간 표현식을 해석.
//
// 지원 형태: 쉼표 구분 AND 조건, 각 항 `<op> <version>`.
// 해석 못 하는 항은 건너뛰고 unknown에 기록 — 호출 측이 이로써 보수 경로를 탐.
func ParseGhsaRange(expr string) (conds []semverRange, unknown []string) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, nil
	}
	for _, part := range strings.Split(expr, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		fields := strings.Fields(part)
		if len(fields) == 0 {
			continue
		}
		if len(fields) == 1 {
			// 맨 버전 번호: 「= 그 버전」으로 취급.
			if v := parseSemver(fields[0]); v.Valid {
				conds = append(conds, semverRange{Op: "=", Ver: v, Raw: part})
				continue
			}
			unknown = append(unknown, part)
			continue
		}
		op := fields[0]
		switch op {
		case "<", "<=", ">", ">=", "=":
		default:
			unknown = append(unknown, part)
			continue
		}
		verStr := fields[1]
		// `<= 2.0`처럼 공백 있는 것도 `<=2.0`(Fields로 이미 분리)도 처리.
		v := parseSemver(verStr)
		if !v.Valid {
			unknown = append(unknown, part)
			continue
		}
		if !v.Comparable {
			// 구간 끝점 자체가 개발판 → 이 조건은 판정 불가, 호출 측이 보수 경로를 타게 넘김.
			unknown = append(unknown, part)
			continue
		}
		conds = append(conds, semverRange{Op: op, Ver: v, Raw: part})
	}
	return conds, unknown
}

// GhsaVersionAffected는 대상 버전이 GHSA가 준 영향 구간 안인지 판단.
//
// 반환 값:
//   - Affected=false: **확실히** 구간 밖(구간 해석 가능 + 대상 버전 해석 가능).
//   - Affected=true: 영향 가능 — 정말 구간 안이거나 **확신이 없음**
//     （버전 해석 불가, 구간에 모르는 연산자, 구간이 빔). 보수 방향은 「차라리 오탐」.
//   - Reason: 사람/모델에게 보여주는 판정 근거.
func GhsaVersionAffected(pkg GhsaPackage, targetVersion string) GhsaAffected {
	res := GhsaAffected{Package: pkg}
	target := parseSemver(targetVersion)
	if strings.TrimSpace(pkg.Range) == "" {
		res.Affected = true
		res.Reason = fmt.Sprintf("GHSA가 영향받는 버전 구간을 주지 않음(패키지 %s) — 영향 가능으로 처리", pkg.Name)
		return res
	}
	conds, unknown := ParseGhsaRange(pkg.Range)
	if len(conds) == 0 {
		res.Affected = true
		res.Reason = fmt.Sprintf("GHSA 버전 구간 %q을(를) 파싱할 수 없음(%s) — 영향 가능으로 처리", pkg.Range, strings.Join(unknown, "; "))
		return res
	}
	if !target.Valid {
		res.Affected = true
		res.Reason = fmt.Sprintf("대상 버전 %q을(를) 파싱할 수 없고 GHSA 구간이 %q임 — 영향 가능으로 처리(수동 확인 필요)", targetVersion, pkg.Range)
		return res
	}
	if !target.Comparable {
		res.Affected = true
		res.Reason = fmt.Sprintf("대상 버전 %q이(가) 개발/프리릴리스 빌드임(버전 번호가 불안정해 안정판 구간과 직접 크기 비교 불가),"+
			"GHSA 구간이 %q임 — 영향 가능으로 처리(수동 확인 필요)", targetVersion, pkg.Range)
		return res
	}
	// 구간 안의 모든 조건을 충족해야 함(AND).
	for _, c := range conds {
		cmp := compareSemver(target, c.Ver)
		ok := false
		switch c.Op {
		case "<":
			ok = cmp < 0
		case "<=":
			ok = cmp <= 0
		case ">":
			ok = cmp > 0
		case ">=":
			ok = cmp >= 0
		case "=":
			ok = cmp == 0
		}
		if !ok {
			res.Affected = false
			res.Reason = fmt.Sprintf("버전 %s이(가) %s을(를) 만족하지 않음(GHSA 구간 %q)", targetVersion, c.Raw, pkg.Range)
			return res
		}
	}
	res.Affected = true
	res.Reason = fmt.Sprintf("버전 %s이(가) GHSA 영향 구간 %q 안에 있음", targetVersion, pkg.Range)
	if len(unknown) > 0 {
		res.Reason += fmt.Sprintf("(구간에서 %s을(를) 인식하지 못해 만족으로 처리함)", strings.Join(unknown, "; "))
	}
	return res
}

// GhsaRangeUndetermined는 GHSA 항목의 버전 정보가 「미확인」인지 판단.
//
// 「미확인」 두 가지:
//  1. 패키지 정보가 아예 없음(GHSA 항목에 affected 없음) — 패키지 수준 취약점이 아님(저장소 수준 advisory 등);
//  2. 패키지는 있는데 구간이 빔 — GHSA도 범위를 아직 안 정함.
//
// NVD의 VersionRangeUndetermined와 같은 일의 두 소스 — **어느 한쪽이 확정하면
// 확정**.
func GhsaRangeUndetermined(f GhsaFinding) bool {
	if len(f.Packages) == 0 {
		return true
	}
	for _, p := range f.Packages {
		if strings.TrimSpace(p.Range) == "" {
			return true
		}
	}
	return false
}
