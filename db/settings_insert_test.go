package db

import (
	"fmt"
	"testing"
	"time"
)

// InsertSettingIfAbsent는 auth.password_hash의 대비: 호출 측 GetSetting 검사는 DB 오류로
// 무력화되거나 동시 요청이 끼어들 수 있어(bcrypt는 수십 밀리초) 「최초에만
// 설정 가능」 보장은 상위 if 판단이 아니라 기본 키 제약에 있어야 함.
func TestInsertSettingIfAbsentDoesNotOverwrite(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer d.Close()

	// 테스트 전용 key를 쓰며 개발 DB의 진짜 auth.password_hash는 절대 안 건드림.
	key := fmt.Sprintf("test.insert_if_absent.%d", time.Now().UnixNano())
	defer func() { _, _ = d.Exec(`DELETE FROM settings WHERE key=$1`, key) }()

	inserted, err := d.InsertSettingIfAbsent(key, "first")
	if err != nil {
		t.Fatal(err)
	}
	if !inserted {
		t.Fatal("首次写入应返回 inserted=true")
	}

	inserted, err = d.InsertSettingIfAbsent(key, "second")
	if err != nil {
		t.Fatal(err)
	}
	if inserted {
		t.Fatal("键已存在时应返回 inserted=false")
	}

	got, ok, err := d.GetSetting(key)
	if err != nil || !ok {
		t.Fatalf("GetSetting: ok=%v err=%v", ok, err)
	}
	if got != "first" {
		t.Fatalf("值被覆盖成 %q，应保持 %q", got, "first")
	}
}
