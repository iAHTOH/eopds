package fb2

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestExtractCover(t *testing.T) {
	const doc = `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0" xmlns:l="http://www.w3.org/1999/xlink">
 <description><title-info><book-title>X</book-title>
  <coverpage><image l:href="#cover.jpg"/></coverpage>
 </title-info></description>
 <body><section><p>t</p></section></body>
 <binary id="cover.jpg" content-type="image/jpeg">/9j/4AAQSkZJRg==</binary>
</FictionBook>`
	opens := 0
	c, data, err := ExtractCover(func() (io.ReadCloser, error) {
		opens++
		return io.NopCloser(strings.NewReader(doc)), nil
	}, true)
	if err != nil {
		t.Fatalf("ExtractCover: %v", err)
	}
	if len(c.Data) == 0 || !bytes.HasPrefix(c.Data, []byte{0xFF, 0xD8, 0xFF}) {
		t.Fatalf("bad jpeg data: %v", c.Data)
	}
	if c.ContentType != "image/jpeg" || c.Ext() != "jpg" {
		t.Fatalf("content-type/ext = %s/%s", c.ContentType, c.Ext())
	}
	if opens != 1 || data == nil || data.Title != "X" {
		t.Fatalf("opens=%d, metadata=%+v", opens, data)
	}
}

func TestExtractCoverReturnsMetadataOnFailure(t *testing.T) {
	const description = `<description><title-info><book-title>X</book-title>
<coverpage><image href="#cover"/></coverpage></title-info></description>`
	for _, test := range []struct {
		name    string
		tail    string
		noCover bool
	}{
		{"absent", `<binary id="other">YWJj</binary>`, true},
		{"broken", `<binary id="cover">!</binary>`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			doc := "<FictionBook>" + description + test.tail + "</FictionBook>"
			_, data, err := ExtractCover(func() (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(doc)), nil
			}, true)
			if err == nil || errors.Is(err, ErrNoCover) != test.noCover || data == nil || data.Title != "X" {
				t.Fatalf("metadata=%+v, err=%v", data, err)
			}
		})
	}
}

func TestExtractCoverWithOutOfOrderBinary(t *testing.T) {
	const description = `<description><title-info><book-title>X</book-title>
<coverpage><image href="#cover"/></coverpage></title-info></description>`
	const early = `<binary id="cover" content-type="image/png">YWJj</binary>`
	for _, test := range []struct {
		name  string
		tail  string
		opens int
		want  string
	}{
		{"before reference", "", 2, "abc"},
		{"duplicate after reference", `<binary id="cover">ZGVm</binary>`, 1, "def"},
	} {
		t.Run(test.name, func(t *testing.T) {
			doc := "<FictionBook>" + early + description + test.tail + "</FictionBook>"
			opens := 0
			cover, data, err := ExtractCover(func() (io.ReadCloser, error) {
				opens++
				return io.NopCloser(strings.NewReader(doc)), nil
			}, true)
			if err != nil || opens != test.opens || string(cover.Data) != test.want || data == nil || data.Title != "X" {
				t.Fatalf("cover=%+v, metadata=%+v, opens=%d, err=%v", cover, data, opens, err)
			}
		})
	}
}
