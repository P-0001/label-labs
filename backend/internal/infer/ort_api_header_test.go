//go:build linux || darwin || windows

package infer

import (
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var updateOrtReference = flag.Bool("update-ort-reference", false, "update the ABI member list from LL_ORT_HEADER")

var (
	headerBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	headerLineComment  = regexp.MustCompile(`//[^\n]*`)
	headerMember       = regexp.MustCompile(`ORT_API2_STATUS\(\s*(\w+)|ORT_CLASS_RELEASE\(\s*(\w+)\s*\)|ORT_API\(\s*[\w\s\*]+?,\s*(\w+)|\(ORT_API_CALL\s*\*\s*(\w+)\)`)
)

// ortAPIMembers returns struct OrtApi member names in declaration order.
func ortAPIMembers(t *testing.T, header string) (members []string, version string) {
	t.Helper()
	raw, err := os.ReadFile(header)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if m := regexp.MustCompile(`#define ORT_API_VERSION (\d+)`).FindStringSubmatch(text); m != nil {
		version = m[1]
	}
	start := strings.Index(text, "struct OrtApi {")
	if start < 0 {
		t.Fatal("struct OrtApi not found in header")
	}
	text = headerLineComment.ReplaceAllString(headerBlockComment.ReplaceAllString(text[start:], ""), "")
	end := strings.Index(text, "\n};")
	if end < 0 {
		t.Fatal("end of struct OrtApi not found")
	}
	for _, m := range headerMember.FindAllStringSubmatch(text[:end], -1) {
		switch {
		case m[1] != "":
			members = append(members, m[1])
		case m[2] != "":
			members = append(members, "Release"+m[2])
		case m[3] != "":
			members = append(members, m[3])
		default:
			members = append(members, m[4])
		}
	}
	return members, version
}

func ortReferencePath(version string) string {
	return filepath.Join("reference", "ort-api-"+version+".txt")
}

func ortReferenceMembers(t *testing.T, version string) []string {
	t.Helper()
	raw, err := os.ReadFile(ortReferencePath(version))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(raw))
}

func TestOrtAPIReferenceMatchesHeader(t *testing.T) {
	header := os.Getenv("LL_ORT_HEADER")
	if header == "" {
		if *updateOrtReference {
			t.Fatal("set LL_ORT_HEADER to the upstream header")
		}
		t.Skip("set LL_ORT_HEADER to verify the upstream ABI")
	}
	members, version := ortAPIMembers(t, header)
	if version == "" || len(members) == 0 {
		t.Fatalf("header has version %q and %d OrtApi members", version, len(members))
	}
	if *updateOrtReference {
		want := strings.Join(members, "\n") + "\n"
		if err := os.WriteFile(ortReferencePath(version), []byte(want), 0644); err != nil {
			t.Fatal(err)
		}
	} else if version != strconv.Itoa(ortAPIVersion) {
		t.Fatalf("upstream ORT_API_VERSION=%s, platform binding uses %d", version, ortAPIVersion)
	}
	if !slices.Equal(ortReferenceMembers(t, version), members) {
		t.Fatalf("ABI reference %s does not match header %s", ortReferencePath(version), header)
	}
}
