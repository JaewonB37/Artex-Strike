package payload

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
)

func TestEveryTemplateBuildsAndHashes(t *testing.T) {
	for _, tpl := range Templates() {
		params := map[string]string{}
		for _, p := range tpl.Params {
			switch p {
			case "url":
				params[p] = "https://example.com/stage.txt"
			default:
				params[p] = "cmd"
			}
		}
		res, err := Build(BuildInput{Template: tpl.ID, Params: params})
		if err != nil {
			t.Fatalf("%s: %v", tpl.ID, err)
		}
		if len(res.SHA256) != 64 || res.Size != len(res.Source) {
			t.Fatalf("%s: bad hash/size", tpl.ID)
		}
		if !res.Scan.Clean {
			t.Fatalf("%s: 生成物包含 high 级自检问题: %+v", tpl.ID, res.Scan.Findings)
		}
	}
}

func TestBase64EncoderIsReversibleForPython(t *testing.T) {
	res, err := Build(BuildInput{Template: "py-exec", Params: map[string]string{"url": "https://example.com/a"},
		Encoders: []string{"base64"}})
	if err != nil {
		t.Fatal(err)
	}
	idx := strings.Index(res.Source, "b64decode('")
	if idx < 0 {
		t.Fatalf("no base64 decoder: %s", res.Source)
	}
	rest := res.Source[idx+len("b64decode('"):]
	end := strings.Index(rest, "'")
	plain, err := base64.StdEncoding.DecodeString(rest[:end])
	if err != nil || !strings.Contains(string(plain), "urlopen") {
		t.Fatalf("decode: %v %q", err, plain)
	}
}

func TestHexAndXorDecoders(t *testing.T) {
	hexRes, err := Build(BuildInput{Template: "py-exec", Params: map[string]string{"url": "https://example.com/a"},
		Encoders: []string{"hex"}})
	if err != nil {
		t.Fatal(err)
	}
	idx := strings.Index(hexRes.Source, "unhexlify('")
	rest := hexRes.Source[idx+len("unhexlify('"):]
	end := strings.Index(rest, "'")
	raw, err := hex.DecodeString(rest[:end])
	if err != nil || !strings.Contains(string(raw), "urlopen") {
		t.Fatalf("hex decode: %v", err)
	}

	xorRes, err := Build(BuildInput{Template: "py-exec", Params: map[string]string{"url": "https://example.com/a"},
		Encoders: []string{"xor:k3y"}})
	if err != nil {
		t.Fatal(err)
	}
	idx = strings.Index(xorRes.Source, "unhexlify('")
	rest = xorRes.Source[idx+len("unhexlify('"):]
	end = strings.Index(rest, "'")
	enc, _ := hex.DecodeString(rest[:end])
	key := []byte("k3y")
	plain := make([]byte, len(enc))
	for i, b := range enc {
		plain[i] = b ^ key[i%len(key)]
	}
	if !strings.Contains(string(plain), "urlopen") {
		t.Fatalf("xor decode mismatch")
	}
}

func TestRejectsUnknownTemplateAndMultiLayer(t *testing.T) {
	if _, err := Build(BuildInput{Template: "nope"}); err == nil {
		t.Fatal("unknown template accepted")
	}
	if _, err := Build(BuildInput{Template: "php-eval", Params: map[string]string{"param": "c"},
		Encoders: []string{"base64", "hex"}}); err == nil {
		t.Fatal("multi-layer should be rejected in v1")
	}
}

func TestScanFlagsPlatformMarkersAndKeys(t *testing.T) {
	res := Scan("// artex-strike\n-----BEGIN PRIVATE KEY-----\n")
	if res.Clean {
		t.Fatal("platform marker/private key must fail self-check")
	}
	if len(res.Findings) < 2 {
		t.Fatalf("findings: %+v", res.Findings)
	}
}

// 회귀(v0.10.1): 인코딩 사슬은 평문도 함께 스캔해야 함. 아니면 base64/hex로 플랫폼 식별자와 개인 키가 숨어 통과.
func TestEncodedPayloadStillScansPlaintext(t *testing.T) {
	for _, enc := range []string{"base64", "hex"} {
		res, err := Build(BuildInput{Template: "sh-exec",
			Params:   map[string]string{"url": "http://example.com/artex_strike.sh"},
			Encoders: []string{enc}})
		if err != nil {
			t.Fatalf("%s: %v", enc, err)
		}
		if res.Scan.Clean {
			t.Fatalf("%s: 编码后 high 级平台标识未被拦截", enc)
		}
		found := false
		for _, f := range res.Scan.Findings {
			if f.Rule == "platform-marker" && f.Level == "high" {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: 缺少 platform-marker 命中: %+v", enc, res.Scan.Findings)
		}
	}
}

// 스캔 API는 base64/hex 한 겹을 풀어 다시 스캔해야 함: A6 실측에서 base64("artex-strike")이 clean 판정됐음.
func TestScanDecodesEncodedPlatformMarker(t *testing.T) {
	for _, src := range []string{
		base64.StdEncoding.EncodeToString([]byte("artex-strike")),
		hex.EncodeToString([]byte("artex-strike")),
	} {
		res := Scan(src)
		if res.Clean {
			t.Errorf("encoded platform marker %q must not be clean: %+v", src, res)
		}
	}
}
