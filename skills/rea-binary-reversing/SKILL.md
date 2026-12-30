---
name: rea-binary-reversing
description: "대상이 네이티브 바이너리, 펌웨어 또는 패키징 산출물의 바이너리 리버싱과 관련된 경우 사용——ELF/PE/Mach-O/.so/.dylib, UEFI 펌웨어 및 ESP 이미지, Go/Rust/.NET NativeAOT 바이너리, PyInstaller/Bun/Deno 패키징 실행 파일, 커널 모듈, 크래시 덤프, PE 인증서/임포트 테이블/오버레이 등의 포맷 인식 파싱. 「포맷별 라우팅 후 정적 분해」 전체 파이프라인을 포괄한다: 샘플 고정, 포맷 식별, 하드닝 점검, 심볼/문자열/메타데이터 복원, 디스어셈블리 및 의사코드 복원, 그리고 「정적 결론 ≠ 런타임 사실」의 증거 규율. 모바일 APK/IPA의 Java/리소스 레이어 분해는 binary-mobile-reversing 또는 apk-reverse를 사용하며, 본 스킬은 그중 네이티브(.so/Mach-O) 부분과 데스크톱/서버 바이너리를 담당한다."
tags:
  cwe: [CWE-798, CWE-312, CWE-200, CWE-489, CWE-295]
  attack: [T1027, T1105, T1409, T1587.001]
  class: [reverse, binary, native, forensics]
---

# 바이너리 리버싱 · rea 방법론 번역

> **출처**: 본 스킬의 방법론은 [morluto/rea](https://github.com/morluto/rea)
> (MIT License)의 `reverse-engineer-anything` 스킬 및 `references/native-and-artifacts.md`
> (업스트림 커밋 eac728f39d5daa45654ba29363b13fe45a383973)를 번역·적용한 것이다.
> 방법론과 도구 체인 매핑만 수행하며 rea 코드는 가져오지 않는다. 업스트림 원문 미러는
> `references/upstream/`에 있으며, `scripts/sync-rea-skills.sh`가 pin 버전에 따라 유지·관리한다.

## 트리거 조건

**본 스킬 사용**: 작업에서 `.so/.dylib/.exe/.elf/Mach-O 실행 파일`, 펌웨어 이미지, 커널 모듈,
core/crash 덤프, PyInstaller/Bun/Deno 단일 실행 파일, PE 리소스/인증서/오버레이, Go/Rust 메타데이터 복원,
APK/IPA에서 분리된 `.so` 심층 분석, Unity IL2CPP `global-metadata.dat` 등이 주어지거나 발견된 경우.

**본 스킬 미사용**:
- 순수 소스 코드 저장소 분석 → `source-code-hunting`(`code_audit`/`code_trace` 도구 체인);
- APK/IPA의 Java/Smali/리소스 레이어 → `binary-mobile-reversing`(진입) 및 `apk-reverse`(심층);
- 미니 프로그램 패키지 → `mini-program`; JS/Electron의 JS 레이어 → `js_audit` + `rea-app-behavior-analysis`.

## 플랫폼 연계(먼저 읽기)

| 시나리오 | 플랫폼 기능 |
|---|---|
| 샘플 고정 | 바이너리를 받으면 먼저 `sha256sum` → `save_evidence`로 해시 등록 보관(해시 먼저, 분석은 나중) |
| 분해 결론 | 함수/문자열/키/메타데이터 → `record_fact` 저장(주소, 원본 파일, 신뢰도) |
| 키/API/서명 | 리버싱으로 확보 후 검증 단계로 전달: `rea-vuln-verification`; API는 `insert_assets` 등록 |
| 알려진 컴포넌트 CVE | 버전/의존성 복원 후 → `search_vulns` / `scan_with_nuclei` |
| 장기 분석 작업 | 대형 펌웨어 일괄 추출 → `job_start` 백그라운드 작업(단일 인텐트 월클락 점유 방지) |

## 핵심 규율(rea 3대 철칙, 번역)

1. **먼저 라우팅하고 착수하라**: 모든 바이너리는 먼저 `file` + magic 바이트로 포맷을 확정한 뒤 도구 체인을 선택한다.
   포맷이 틀리면 이후 작업은 전부 노이즈다——파일명/확장자만으로 포맷을 추측하지 않는다.
2. **관찰 / 추론 / 미상 3분류**: 모든 결론에 어느 범주인지 표기한다. 정적 분석으로 본 것은 **사실 후보**이지
   런타임 사실이 아니다; 「정적 차이」를 「행위 차이」로 적어서는 안 되며, 런타임 확인은 `rea-app-behavior-analysis`를 사용한다.
3. **요약 우선, 페이지 단위로 세부 조회**: 대형 바이너리는 먼저 파일 헤더/섹션 테이블/임포트·익스포트 요약을 확보한 뒤
   필요에 따라 특정 함수/문자열/바이트 구간에 집중한다; 전체 디스어셈블리를 한 번에 펼치지 않는다.

## 워크플로

### 1. 샘플 고정 및 포맷 라우팅(Triage)

```bash
sha256sum target.bin          # 먼저 해시 계산 → save_evidence
file target.bin               # magic 식별, 확장자만 보지 말 것
xxd target.bin | head -4      # 수동 magic 확인: \x7fELF / MZ / CF FA ED FE(Mach-O) / 0xE9(ESP)
```

| 포맷 | 라우팅 |
|---|---|
| ELF | readelf/objdump; `.so` 핵심: 익스포트 테이블, PLT/GOT, init_array |
| PE | pefile 스크립트 또는 `objdump -x`; 핵심: 임포트 테이블, TLS 콜백, 오버레이, Authenticode |
| Mach-O / Universal Binary | `lipo -thin` 후 `otool -l`; 핵심: `__text`/`__objc`, LC_* |
| 펌웨어/ESP | binwalk/uextract 계층별 언패킹; ESP는 `0xE9` 헤더 확인; 추출 후 계층별 재귀 분석 |
| Go 바이너리 | `go version -m target.bin` 또는 readelf로 `go.buildinfo` 탐색; 심볼 테이블로 함수명 복원 |
| Rust | cargo-auditable 섹션(`readelf -S`로 `.dep-v0` 탐색) |
| .NET NativeAOT | 네이티브 PE/ELF 경로 적용; 메타데이터 복원은 `references/native-and-artifacts.zh.md` 참조 |
| PyInstaller/Bun/Deno 단일 파일 | 먼저 컨테이너 기준으로 분리(pyinstxtractor / bun 모듈 그래프 / deno vfs) 후 내부 분석 |
| IL2CPP | `global-metadata.dat`와 바이너리 페어링하여 클래스/메서드명 복원(il2cppdumper 방식) |
| 크래시 덤프/core | gdb 로드 후 스택 리플레이; Apple `.ips`는 심볼화 도구 사용 |

### 2. 하드닝 및 메타데이터 점검(선행 스캔)

```bash
checksec --file=target.bin            # PIE/NX/RELRO/canary 요약
readelf -hW target.bin                # 헤더 및 타입
readelf -SW target.bin | grep -E '\.(text|rodata|data|bss|init_array)'   # 섹션 레이아웃
objdump -T target.bin | grep -iE 'exec|system|socket|crypt|mmap'          # 위험 임포트
readelf -Ws target.bin | grep -iE 'key|secret|pass|token|sign|verify|decrypt'  # 민감 심볼
strings -n8 target.bin | grep -iE 'https?://|api[_-]?key|secret|BEGIN |password' 
```

산출물: **하드닝 현황 목록**(활성/비활성 완화 기법), **위험 임포트 테이블**, **민감 심볼 및 문자열 집합**.
모두 fact로 저장하며 URL/키는 원문 그대로 보관한다(보고서에서는 마스킹).

### 3. 디스어셈블리 / 디컴파일(문제 중심 집중, 전체 전개 금지)

- **현재 질문에만 답한다**: 함수 목록 확보 → 진입점/콜백 위치 파악 → xrefs → 의사코드 순으로 단계적 집중;
  「완전성」을 위해 모든 함수를 디컴파일하지 않는다.
- 호스트 도구 체인(필요 시 설치): `radare2`(`r2 -A target.bin` → `afl`/`axt`/`pdf @ main`),
  `ghidra`(headless: `analyzeHeadless <proj> <name> -import target.bin -postScript ...`),
  `objdump -d -M intel`(도구가 없을 때의 폴백).
- 대상 함수 유형 속독: 암호학 함수(AES 라운드 상수), 서명/검증 분기(`verify` 직전의
  `strcmp`/`memcmp`), 프로토콜 패킹(`send`/`recv` 직전의 길이 필드), 안티 디버깅(`ptrace`/`IsDebuggerPresent`).

### 4. 결론 및 증거

- 모든 결론에 명확히 기재: **관찰(바이트/어셈블리 사실) → 추론(의미) → 미상(부족한 정보)**;
- 키/알고리즘/의심 경로 → `record_fact` + `rea-vuln-verification` 검증 큐에 등록;
- 하드닝 결함(예: NX 비활성, 서명 검증 부재) → `report_finding`(checksec/readelf 원본 출력 증거 첨부);
- 정적 결론 중 「런타임 확인 필요」 항목 발견 시 → 추측하지 말고 `rea-app-behavior-analysis`로 전달/전환.

## 도구 체인 매핑(rea bridge → 플랫폼 기존 기능)

| rea 기능(bridge/MCP 도구) | 플랫폼 구현 방식 | 결정 |
|---|---|---|
| `inspect_binary_hardening` | Bash `checksec` / `readelf -lW` | 직접 매핑, 래핑 없음 |
| `inspect_pe_imports/certificates/load_config` | `objdump -x` / pefile Python 원라이너 스크립트 | 직접 매핑 |
| `inspect_native_exports` / `inspect_elf_*` | `readelf` / `objdump -T` | 직접 매핑 |
| `inspect_go_binary` / `inspect_rust_binary` | `go version -m` / readelf 섹션 파싱 | 직접 매핑 |
| `open_binary` + Ghidra/IDA/Cutter provider | 호스트 도구(r2/ghidra headless/objdump), `hosttools` 필요 시 설치 | 호스트 재사용, Go 래핑 미구현(사유는 docs/rea-skill-integration.md 참조) |
| `inspect_il2cpp_metadata` / `inspect_python_pyc` / 각 패키징 포맷 | Bash + 기존 오픈소스 유틸리티(il2cppdumper/pycdc 등, 호스트 필요 시 설치) | 호스트 재사용 |
| `extract_firmware`(binwalk/unblob) | Bash `binwalk -e` / `unblob` | 직접 매핑 |
| `inspect_yara_matches` | Bash `yara`(호스트) | 직접 매핑 |

## 출력 규범

- fact 필수 항목: 샘플 sha256, 원본 파일, 바이트/심볼 증거 원문, 신뢰도(관찰/추론/미상);
- finding 필수 항목: checksec/readelf/objdump 원본 출력(evidence 저장), 영향 범위(누구에게 악용 가능한지);
- 정적 분석만으로 런타임 행위를 보았다고 주장하지 않는다; 불확실하면 「런타임 미확인, 동적 관찰 필요」로 기재;
- 마무리: `references/native-and-artifacts.zh.md`에 포맷별 심층 분석 속독 참고서가 있으므로 필요에 따라 펼쳐본다.
