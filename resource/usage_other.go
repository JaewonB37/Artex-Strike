//go:build !linux

package resource

// samplePlatform은 비 Linux에서 사용 불가를 반환: 개발 장비(Windows/macOS)는 /proc/stat이 없고,
// 0%를 억지로 넣으면 「장비가 한가하다」로 오해된다. 프런트엔드는 Available=false에 따라 「—」 표시.
func samplePlatform(string) usageSample { return usageSample{} }
