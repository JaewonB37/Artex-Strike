package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
)

// read_output(v0.4.92 검증 계층 스프린트): 「SDK의 초장문 출력 저장 파일」을 줄 윈도로 되읽는다.
//
// 배경: 도구 출력이 너무 길면 norma가 전량을 runDir/cmd-output/에 저장하고 반향 머리 부분에 절대
// 경로 포인터를 준다. 이전에는 모델이 Bash cat/sed로만 되읽을 수 있었다(전체 왕복, 경로를 잘못 읽기 쉬움). 이 도구는
// 경로를 cmd-output 디렉터리 안으로 한정하고(basename 검증으로 이탈 방지), 줄 윈도로 가져오며, 총 줄 수
// 메타데이터를 함께 제공해 token을 아끼면서 정보도 잃지 않는다(「되읽을 수 있는 생략」 철학의 마무리 부품).
func (t *ToolSet) readOutput() actool.CoreTool {
	return readTool(
		"read_output",
		"「도구의 긴 출력 저장 파일」(도구 반향 헤더가 가리키는 cmd-output/ 아래 경로)을 줄 단위 창으로 다시 읽습니다."+
			"큰 파일은 먼저 전체 줄 수와 헤더 요약을 본 뒤 offset/lines로 페이지를 넘겨 핵심 부분을 찾으세요. Bash cat보다 token을 아낍니다."+
			"파일 이름은 cmd-output/ 아래 파일 이름만 주면 됩니다(디렉터리 자동 제한, 범위 이탈 방지).",
		obj(map[string]any{
			"file":   str("저장 파일 이름(예: output-1730000000-1.txt; 반향 헤더가 준 전체 경로도 허용)"),
			"offset": intp("시작 줄 번호(1부터), 기본 1"),
			"lines":  intp("반환 줄 수, 기본 100, 최대 500"),
		}),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				File   string `json:"file"`
				Offset int    `json:"offset"`
				Lines  int    `json:"lines"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(fmt.Sprintf("파라미터 파싱 실패: %v", err)), nil
			}
			if strings.TrimSpace(a.File) == "" {
				return actool.Errorf("file은 필수입니다(반향 헤더가 가리키는 저장 파일 경로 또는 파일 이름)"), nil
			}
			// 경로 제한: basename만 허용하며 이 run의 cmd-output 디렉터리 안으로 떨어진다.
			name := filepath.Base(strings.TrimSpace(a.File))
			if t.runDir == "" {
				return actool.Errorf("현재 run에 작업 디렉터리가 없습니다(read_output은 ToolOutputDir이 설정된 agent에서만 사용 가능)"), nil
			}
			path := filepath.Join(cmdOutDir(t.runDir), name)
			f, err := os.Open(path)
			if err != nil {
				return actool.Errorf(fmt.Sprintf("파일이 없거나 읽을 수 없습니다(%s): %v. 참고: 이번 run의 cmd-output 저장 파일만 다시 읽을 수 있습니다", name, err)), nil
			}
			defer f.Close()

			offset := a.Offset
			if offset < 1 {
				offset = 1
			}
			limit := a.Lines
			if limit <= 0 {
				limit = 100
			}
			if limit > 500 {
				limit = 500
			}
			var (
				all   []string
				bytes int64
			)
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024) // 한 줄 상한 4MB(파일당 한도에 맞춤)
			for sc.Scan() {
				all = append(all, sc.Text())
				bytes += int64(len(sc.Bytes())) + 1
			}
			if err := sc.Err(); err != nil {
				return actool.Errorf(fmt.Sprintf("읽기 실패: %v", err)), nil
			}
			total := len(all)
			if offset > total {
				return actool.Text(fmt.Sprintf("offset %d이(가) 전체 줄 수 %d을(를) 넘습니다(파일 %d바이트). offset=%d로 끝부분을 읽으세요.", offset, total, bytes, max(total-limit+1, 1))), nil
			}
			end := min(offset+limit-1, total)
			var b strings.Builder
			fmt.Fprintf(&b, "파일 %s: 총 %d줄, %d바이트; %d–%d줄 표시.\n", name, total, bytes, offset, end)
			for i := offset; i <= end; i++ {
				fmt.Fprintf(&b, "%d: %s\n", i, all[i-1])
			}
			if end < total {
				fmt.Fprintf(&b, "(표시되지 않은 줄 %d개; offset=%d로 다음 페이지)", total-end, end+1)
			}
			return actool.Text(b.String()), nil
		})
}
