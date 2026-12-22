package metadata

import (
	"encoding/xml"
	"strings"
)

func init() {
	Register("comicinfo", Agent{File: "ComicInfo.xml", Ext: ".ComicInfo.xml", Render: comicInfo})
}

// https://anansi-project.github.io/docs/comicinfo/schemas/v2.0
type comicInfoXML struct {
	XMLName     xml.Name `xml:"ComicInfo"`
	Title       string   `xml:"Title,omitempty"`
	Series      string   `xml:"Series,omitempty"`
	Number      string   `xml:"Number,omitempty"`
	Web         string   `xml:"Web,omitempty"`
	Year        string   `xml:"Year,omitempty"`
	Month       string   `xml:"Month,omitempty"`
	Day         string   `xml:"Day,omitempty"`
	Editor      string   `xml:"Editor,omitempty"` // scanlation groups (kept from v2 for existing libraries)
	PageCount   int      `xml:"PageCount,omitempty"`
	LanguageISO string   `xml:"LanguageISO,omitempty"`
}

func comicInfo(i Info) ([]byte, error) {
	c := i.Chapter
	x := comicInfoXML{
		Title: title(c), Series: i.Series, Number: c.Num, Web: c.URL,
		Editor: strings.Join(c.Groups, ", "), PageCount: i.Pages, LanguageISO: c.Lang,
	}
	if d := strings.Split(c.Date, "-"); len(d) == 3 {
		x.Year, x.Month, x.Day = d[0], d[1], d[2]
	}
	b, err := xml.MarshalIndent(x, "", "  ")
	return append([]byte(xml.Header), b...), err
}
