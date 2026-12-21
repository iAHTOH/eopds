package bookformat

import (
	"archive/zip"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/iAHTOH/eopds/internal/media/fb2"
	meta "github.com/iAHTOH/eopds/internal/media/metadata"
)

type epubPackage struct {
	Metadata struct {
		Titles      []string   `xml:"title"`
		Authors     []string   `xml:"creator"`
		Languages   []string   `xml:"language"`
		Dates       []string   `xml:"date"`
		Subjects    []string   `xml:"subject"`
		Description markupText `xml:"description"`
		Meta        []struct {
			Name     string `xml:"name,attr"`
			Content  string `xml:"content,attr"`
			Property string `xml:"property,attr"`
			Refines  string `xml:"refines,attr"`
			ID       string `xml:"id,attr"`
			Value    string `xml:",chardata"`
		} `xml:"meta"`
	} `xml:"metadata"`
	Items []struct {
		ID         string `xml:"id,attr"`
		Href       string `xml:"href,attr"`
		Properties string `xml:"properties,attr"`
	} `xml:"manifest>item"`
}

func readEPUB(zr *zip.Reader, wantCover bool) (meta.BookData, fb2.Cover, error) {
	var container struct {
		Rootfiles []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := readXML(zr, "META-INF/container.xml", &container); err != nil {
		return meta.BookData{}, fb2.Cover{}, err
	}
	if len(container.Rootfiles) == 0 {
		return meta.BookData{}, fb2.Cover{}, os.ErrNotExist
	}
	opf := container.Rootfiles[0].Path
	var p epubPackage
	if err := readXML(zr, opf, &p); err != nil {
		return meta.BookData{}, fb2.Cover{}, err
	}
	m := p.Metadata
	data := meta.BookData{Title: first(m.Titles), Authors: nonempty(m.Authors), Lang: first(m.Languages), DocDate: date(first(m.Dates)),
		Annotation: stripMarkup(string(m.Description)), Genres: nonempty(m.Subjects)}
	var series, seriesID, seriesIndex, coverID string
	for _, entry := range m.Meta {
		switch entry.Name {
		case "calibre:series":
			series = text(entry.Content)
		case "calibre:series_index":
			seriesIndex = entry.Content
		case "cover":
			coverID = entry.Content
		}
		if entry.Property == "belongs-to-collection" && series == "" {
			series, seriesID = text(entry.Value), entry.ID
		}
	}
	if seriesID != "" && seriesIndex == "" {
		for _, entry := range m.Meta {
			if entry.Refines == "#"+seriesID && entry.Property == "group-position" {
				seriesIndex = text(entry.Value)
			}
			if entry.Refines == "#"+seriesID && entry.Property == "collection-type" && text(entry.Value) != "series" {
				series = ""
			}
		}
	}
	if series != "" {
		n, _ := strconv.ParseFloat(seriesIndex, 64)
		idx := 0
		if n >= 0 && n <= 2147483647 {
			idx = int(n)
		}
		data.Series = &meta.Series{Title: series, Index: idx}
	}
	if !wantCover {
		return data, fb2.Cover{}, nil
	}
	for _, item := range p.Items {
		if (coverID != "" && item.ID == coverID) || strings.Contains(" "+strings.Join(strings.Fields(item.Properties), " ")+" ", " cover-image ") {
			u, err := url.Parse(item.Href)
			if err != nil || u.IsAbs() || u.Host != "" {
				continue
			}
			cover, err := zipImage(zr, path.Join(path.Dir(opf), u.Path))
			if err == nil {
				return data, cover, nil
			}
		}
	}
	return data, fb2.Cover{}, fb2.ErrNoCover
}

func readDOCX(zr *zip.Reader, wantCover bool) (meta.BookData, fb2.Cover, error) {
	var p struct {
		Title       string     `xml:"title"`
		Creator     string     `xml:"creator"`
		Description markupText `xml:"description"`
		Language    string     `xml:"language"`
		Created     string     `xml:"created"`
	}
	err := readXML(zr, "docProps/core.xml", &p)
	if err != nil && !os.IsNotExist(err) {
		return meta.BookData{}, fb2.Cover{}, err
	}
	data := meta.BookData{Title: text(p.Title), Authors: nonempty([]string{p.Creator}), Annotation: stripMarkup(string(p.Description)), Lang: text(p.Language), DocDate: date(p.Created)}
	if !wantCover {
		return data, fb2.Cover{}, nil
	}
	for _, name := range []string{"docProps/thumbnail.jpeg", "docProps/thumbnail.jpg", "docProps/thumbnail.png"} {
		if cover, err := zipImage(zr, name); err == nil {
			return data, cover, nil
		}
	}
	return data, fb2.Cover{}, fb2.ErrNoCover
}

func zipImage(zr *zip.Reader, name string) (fb2.Cover, error) {
	data, err := readMember(zr, name, maxCover)
	if err != nil {
		return fb2.Cover{}, err
	}
	typ := http.DetectContentType(data)
	switch typ {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return fb2.Cover{Data: data, ContentType: typ}, nil
	}
	return fb2.Cover{}, fb2.ErrNoCover
}
