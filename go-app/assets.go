// Berkas statis dengan alamat berversi (/static/app.css?v=ab12cd34), supaya
// peramban cukup mengunduhnya sekali sampai isinya berubah.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"path"
	"strings"
)

type staticFile struct {
	body, gzipped []byte
	hash          string
	kind          string
}

var staticIndex = loadStatic()

func loadStatic() map[string]staticFile {
	index := map[string]staticFile{}
	kinds := map[string]string{".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".svg": "image/svg+xml"}
	err := fs.WalkDir(webFiles, "web/static", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := webFiles.ReadFile(name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		file := staticFile{body: body, hash: hex.EncodeToString(sum[:4]), kind: kinds[path.Ext(name)]}
		if file.kind == "" {
			file.kind = mime.TypeByExtension(path.Ext(name))
		}
		var packed bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&packed, gzip.BestCompression)
		zw.Write(body)
		zw.Close()
		if packed.Len() < len(body) {
			file.gzipped = packed.Bytes()
		}
		index[strings.TrimPrefix(name, "web/static/")] = file
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}
	return index
}

// asset dipakai di template: {{asset "app.css"}}.
func asset(name string) string {
	return "/static/" + name + "?v=" + staticIndex[name].hash
}

func staticFiles() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file, ok := staticIndex[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", file.kind)
		h.Set("ETag", `"`+file.hash+`"`)
		h.Set("Vary", "Accept-Encoding")
		if r.URL.Query().Get("v") == file.hash {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		if r.Header.Get("If-None-Match") == `"`+file.hash+`"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		body := file.body
		if file.gzipped != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			h.Set("Content-Encoding", "gzip")
			body = file.gzipped
		}
		w.Write(body)
	})
}
