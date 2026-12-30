package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

//go:embed web/index.html
var indexHTML string

// Precompressed SPA shell: the single-file frontend is ~290KB, and it
// was served uncompressed with no-store on every page load — over the
// reverse proxy on mobile that alone kept the page on 加载中. Gzip it
// once at startup (~82KB) and serve with an ETag so repeat loads
// revalidate to a 304 instead of re-downloading the whole shell.
var indexHTMLGzip []byte
var indexETag string

func init() {
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = gz.Write([]byte(indexHTML))
	_ = gz.Close()
	indexHTMLGzip = buf.Bytes()
	sum := sha256.Sum256([]byte(indexHTML))
	indexETag = `"` + hex.EncodeToString(sum[:12]) + `"`
}
