package db

import "testing"

// 비전 3상태와 탐지 캐시는 전체 경로를 왕복해야 함: profileCols(목록) / profileColsKey(단일 행)
// 두 열 목록이 모두 어긋나면 안 됨. 일반 저장은 vision_mode를 쓰지만 탐지 열은 건드리면 안 됨(아니면 편집 한 번에
// 유효 캐시가 비워져 다음 저장 때 이미지 요청을 또 낭비).
func TestProfileVisionRoundTrip(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { d.Close() })

	id, err := d.SaveProfile(&LLMProfile{
		Name: "t-vision", Format: "openai", Model: "m", APIKey: "k",
		VisionMode: "on",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM llm_profiles WHERE id=$1`, id) })

	p, err := d.ProfileByID(id)
	if err != nil || p == nil {
		t.Fatalf("ProfileByID: %v, p=%v", err, p)
	}
	if p.VisionMode != "on" || p.VisionProbe != "" || p.VisionProbeSig != "" {
		t.Fatalf("keyed load: mode=%q probe=%q sig=%q", p.VisionMode, p.VisionProbe, p.VisionProbeSig)
	}

	ps, err := d.ListProfiles()
	if err != nil {
		t.Fatal(err)
	}
	var found *LLMProfile
	for _, x := range ps {
		if x.ID == id {
			found = x
		}
	}
	if found == nil {
		t.Fatal("profile missing from ListProfiles")
	}
	if found.VisionMode != "on" {
		t.Fatalf("list load: vision_mode=%q", found.VisionMode)
	}

	// Probe cache survives an unrelated save (blank key branch included).
	if err := d.SetVisionProbe(id, "off", "sig-1"); err != nil {
		t.Fatal(err)
	}
	p.APIKey = ""
	p.VisionMode = "" // back to auto
	if _, err := d.SaveProfile(p); err != nil {
		t.Fatal(err)
	}
	after, err := d.ProfileByID(id)
	if err != nil || after == nil {
		t.Fatalf("reload: %v", err)
	}
	if after.VisionMode != "" {
		t.Fatalf("save must persist the tri-state, got %q", after.VisionMode)
	}
	if after.VisionProbe != "off" || after.VisionProbeSig != "sig-1" {
		t.Fatalf("save must not clear the probe cache, got %q/%q", after.VisionProbe, after.VisionProbeSig)
	}
	if after.APIKey != "k" {
		t.Fatalf("blank key on update must keep the stored one, got %q", after.APIKey)
	}
}

// 불법 3상태/탐지 값은 DB에 쓰기 전에 거부해야 하며 DB CHECK의 500을 호출 측에 던지면 안 됨.
// 합법 값은 DB CHECK가 대비(여기서는 응용 계층의 탐지 쓰기 제약만 검증).
func TestSetVisionProbeRejectsUnknownValue(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { d.Close() })

	id, err := d.SaveProfile(&LLMProfile{Name: "t-vision-reject", Format: "openai", Model: "m", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM llm_profiles WHERE id=$1`, id) })

	if err := d.SetVisionProbe(id, "maybe", "sig"); err == nil {
		t.Fatal("非法探测值必须被拒绝")
	}
	if err := d.SetVisionProbe(id, "", ""); err != nil {
		t.Fatalf("清空探测结果应成功: %v", err)
	}
}
