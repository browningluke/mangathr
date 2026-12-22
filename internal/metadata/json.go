package metadata

import "encoding/json"

func init() {
	Register("json", Agent{File: "metadata.json", Ext: ".json", Render: jsonInfo})
}

func jsonInfo(i Info) ([]byte, error) {
	return json.MarshalIndent(struct {
		Series  string `json:"series"`
		Source  string `json:"source"`
		Title   string `json:"title"`
		Chapter any    `json:"chapter"`
		Pages   int    `json:"pages"`
	}{i.Series, i.Source, title(i.Chapter), i.Chapter, i.Pages}, "", "  ")
}
