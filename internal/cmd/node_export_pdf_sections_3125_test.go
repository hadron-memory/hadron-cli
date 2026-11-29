package cmd

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"
)

// cli#3125 (cor:int:020:02 R8/R9): a PDF prints the content and the sections
// the caller adds. --section with --format pdf rides the presentation query
// (full: false) exactly as for md/json; no --section keeps the canonical query.
func TestNodeExportPDFSections3125(t *testing.T) {
	pdf := "%PDF-1.7\n\x00\x01body\xff\n%%EOF"
	b64 := base64.StdEncoding.EncodeToString([]byte(pdf))
	resp := nodeExportRespEnc("PDF", "BASE64", "application/pdf", "flaky-ci.pdf", b64)
	responses := map[string]string{
		"ResolveUrn":         resolveNodeJSON,
		"NodeExport":         resp,
		"NodeExportSections": resp,
		"NodeExportMeta":     exportMetaJSON,
	}

	t.Run("sections ride the presentation query and the file is written", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "x.pdf")
		captured, out, err := run1341(t, responses, "node", "export", nodeURN, "--format", "pdf", "--section", "data", "--section", "edges", "-o", file)
		if err != nil {
			t.Fatalf("execute: %v\n%s", err, out)
		}
		v := vars1341(t, captured, "NodeExportSections")
		if asJSON(v["sections"]) != `["DATA","EDGES"]` || v["format"] != "PDF" {
			t.Errorf("vars = %v", v)
		}
		if _, sent := captured["NodeExport"]; sent {
			t.Errorf("a sectioned PDF must not use the canonical query")
		}
		if got := mustRead(t, file); got != pdf {
			t.Errorf("file must be the decoded PDF bytes, got %q", got)
		}
	})

	t.Run("content is accepted on a PDF", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "x.pdf")
		captured, out, err := run1341(t, responses, "node", "export", nodeURN, "--section", "content", "-o", file)
		if err != nil {
			t.Fatalf("execute: %v\n%s", err, out)
		}
		if v := vars1341(t, captured, "NodeExportSections"); asJSON(v["sections"]) != `["CONTENT"]` || v["format"] != "PDF" {
			t.Errorf("vars = %v", v)
		}
	})

	t.Run("no section keeps the canonical query", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "x.pdf")
		captured, out, err := run1341(t, responses, "node", "export", nodeURN, "--format", "pdf", "-o", file)
		if err != nil {
			t.Fatalf("execute: %v\n%s", err, out)
		}
		if _, sent := captured["NodeExportSections"]; sent {
			t.Errorf("a PDF with no --section must keep the existing request")
		}
		if v := vars1341(t, captured, "NodeExport"); v["format"] != "PDF" {
			t.Errorf("vars = %v", v)
		}
	})

	t.Run("an unknown section and a missing -o are still refused before sending", func(t *testing.T) {
		for _, bad := range [][]string{{"--format", "pdf", "--section", "bogus", "-o", "x.pdf"}, {"--format", "pdf", "--section", "data"}} {
			captured, _, err := run1341(t, responses, append([]string{"node", "export", nodeURN}, bad...)...)
			refused1341(t, captured, err, strings.Join(bad, " "), "NodeExportSections", "NodeExport")
		}
	})
}
