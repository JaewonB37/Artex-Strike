//go:build !linux

package resource

import (
	"runtime"
	"time"
)

// Detect는 비 Linux에서는 CPU 코어 수만 탐지한다. 메모리/디스크/부하는 이식 가능한 무료 탐지 수단이
// 없어: 여기서는 사실대로 unknown 표시하고 Build가 8G 보수 추정을 쓰게 하며, 탐지에 성공한 척하지 않는다.
func Detect(dataDir string) Capacity {
	return Capacity{
		CPUCores:   float64(runtime.NumCPU()),
		Warnings:   []string{"비Linux 플랫폼: 메모리/디스크/부하 미탐지, 메모리는 8G로 보수적 추정; 리소스 계획은 참고용"},
		DetectedAt: time.Now(),
	}
}
