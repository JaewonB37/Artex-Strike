# 네이티브 및 패키징 산출물 심층 분석 속독 참고서(rea 번역판)

> [morluto/rea](https://github.com/morluto/rea)(MIT License) `reverse-engineer-anything` 스킬의
> `references/native-and-artifacts.md`(업스트림 커밋 eac728f39d5daa45654ba29363b13fe45a383973)를
> 번역·요약하고, rea MCP 도구명을 플랫폼에서 사용 가능한 Bash/호스트 도구로 매핑했다.
> 원문 미러는 `references/upstream/`을 참조한다.

## 0. 공통 규율

- 모든 샘플은 먼저 **SHA-256 신원**을 확정한다(`sha256sum` → `save_evidence`). 이후 모든 결론은 이 신원에 귀속되며,
  파일이 교체되거나 리패키징되어 신원이 바뀌면 기존 결론을 혼용할 수 없다.
- **요약 우선**: 대형 바이너리는 먼저 「파일 헤더 + 섹션 테이블 + 임포트·익스포트 요약」을 확보하고,
  집중 분석 시에만 단일 함수/바이트 구간을 조회한다. 전체 디스어셈블리를 한 번에 펼치지 않는다.
- 정적 결론 ≠ 런타임 사실: 본 문서는 모두 정적 기법이며, 「런타임에 실제로 도달하는지」는
  `rea-app-behavior-analysis`의 역할이므로 정적 측에서는 후보로만 기재한다.

## 1. 포맷별 라우팅(빠른 참조표)

| 대상 | 우선 도구 체인 | 핵심 포인트 |
|---|---|---|
| ELF(Linux 바이너리/.so) | `readelf -hW/-SW/-lW`, `objdump -d -M intel` | `init_array`(main 이전 실행 코드), PLT/GOT, `-z` 섹션 권한 확인 |
| PE(Windows exe/dll) | `objdump -x` 또는 pefile 스크립트 | 임포트 테이블, TLS 콜백, 오버레이(overlay: `certutil -dump` 또는 섹션 테이블 끝 오프셋 계산), Authenticode |
| Mach-O | `lipo -thin` 후 `otool -l/-tv` | Universal Binary는 먼저 thin 처리; LC_* 및 `__objc` 섹션 |
| 펌웨어/ESP | `binwalk -e`, `unblob` | ESP는 `0xE9` magic 확인; 파일시스템 추출 후 계층별 재귀 분석 |
| Go 바이너리 | `go version -m target.bin`; readelf로 `go.buildinfo` 탐색 | 심볼 테이블에 함수명 포함(비 strip 시); 문자열은 NUL 없는 `(ptr,len)` 구조 |
| Rust | `readelf -S`로 `.dep-v0` 섹션 탐색(cargo-auditable) | 의존성 목록을 CVE 매칭에 활용(→ `search_vulns`) |
| .NET NativeAOT | 네이티브 PE/ELF 경로 적용, 메타데이터는 별도 조회 | 의사코드 활용 가능; 메타데이터 복원은 제한적이므로 upstream 원문 NativeAOT 절 참조 |
| PyInstaller | pyinstxtractor 방식으로 CArchive 추출 | bootloader는 껍데기일 뿐이며 애플리케이션 계층은 CArchive 내부에 존재 |
| Bun 단일 파일 | 모듈 그래프가 애플리케이션 계층 | 내장 JS 추출 후 `js_audit` 수행 |
| Deno 단일 파일 | 내장 vfs가 애플리케이션 계층 | 파일 및 호환 JS 추출 후 분석; env 값과 CA 바이트는 개수/길이만 기록하고 프로그램은 실행하지 않음 |
| IL2CPP | `global-metadata.dat` + 페어링 바이너리 | 클래스/메서드명 복원 후 디스어셈블리 진행 |
| 커널 모듈(.ko) | `modinfo`, `readelf` | 버전과 `CONFIG_*` 함께 기록 |
| 크래시 덤프 core | gdb `-batch -ex bt` 로드 후 리플레이 | 과거 PID이며 활성 프로세스를 선택하지 않음; `.ips`는 심볼화 도구 사용 |
| 인증서/서명 계열 | `osslsigncode`/`codesign`/`apksigner` | 신원과 무결성 사실만 추출하며 「신뢰할 수 있음」이라는 결론을 내리지 않음 |

## 2. 하드닝 점검(`inspect_binary_hardening` 등가)

```bash
checksec --file=target.bin
readelf -lW target.bin | grep -E 'GNU_STACK|GNU_RELRO'   # NX / RELRO
readelf -hW target.bin | grep Type                        # PIE
```

「완화 기법 활성/비활성 목록」 산출 → 취약한 완화 설정(예: 스택 실행 가능, RELRO 부재)은 finding 소재(원본 출력 증거 첨부).

## 3. 메타데이터 및 심볼 복원

- **Go**: `go version -m`(컴파일 버전, 모듈 버전, 빌드 설정); `include_string_literals` 방식 =
  read-only 섹션에서 워드 정렬된 `(ptr,len)` UTF-8 문자열 탐색(`strings -n8 -el` 또는 `r2 /az`).
- **Rust**: cargo-auditable 의존성 목록 → CycloneDX 생성 방식 → 바로 `search_vulns`.
- **Maven/Gradle 메타데이터**: pom.xml / `.module` 내 의존성 버전 → CVE 매칭.
- **PE 인증서/임포트/로드 설정**: 각각 별도로 기록하며 「서명=신뢰 가능」으로 추론하지 않음.
- **익스포트 테이블**: `objdump -T`(ELF) / `dumpbin /exports` 방식(PE)——API 표면 목록.

## 4. 집중 디스어셈블리(현재 질문에만 응답)

1. 함수 목록: `r2 -A target.bin -c 'afl'` 또는 `nm`;
2. 진입점/콜백 위치 파악: main, init_array, 익스포트 함수, 이벤트 콜백(GUI 메시지 테이블);
3. 교차 참조: `axt <addr>`(r2) 또는 Ghidra references;
4. 의사코드: ghidra headless `analyzeHeadless` + 디컴파일 스크립트(호스트 필요 시 설치) 또는 어셈블리 직접 판독;
5. 암호학 식별: AES 라운드 상수, SHA 초기 벡터, Base64 테이블; 서명 검증 직전의 `memcmp`/`strcmp` 탐색.

Ghidra 크로스 프로세스 편집 가능 분석(업스트림의 checkpoint 워크플로)의 플랫폼 등가 방식:
프로젝트 디렉터리를 작업 `runDir`에 고정하고 `save_evidence`에 분석 데이터베이스 경로를 등록하여
후속 인텐트에서 재사용함으로써 반복 콜드 임포트를 방지한다.

## 5. 패키지 및 추출(Packages and extraction)

- 먼저 컨테이너 신원(ZIP/APK/IPA/MSIX/DMG/PyInstaller)을 확인한 뒤 해당 언패커를 사용한다.
- 언패킹 산출물의 각 파일마다 해시를 등록(`save_evidence`)하여 「원본 파일 범위」 추적성을 유지한다.
- 부분 언패킹 실패 ≠ 해당 파일 부재(coverage 선언을 명확히 기재).

## 6. 버전 비교(native function matching 등가)

- 두 버전에서 각각 함수 목록 + 대상 함수의 바이트/의사코드를 추출하고, 먼저 고유 이름으로 페어링한 뒤 바이트를 비교한다.
- 단순히 「매칭」만을 위해 모든 함수를 디컴파일하는 것은 낭비이므로 선택된 함수에만 수행한다.
- 차이 = 「정적 차이(행위 후보)」이며, 실제 행위 차이는 `rea-app-behavior-analysis`의 런타임 대조로 확인해야 한다.
