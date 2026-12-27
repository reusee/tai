package blocks

import (
	"encoding/xml"
	"fmt"
	"net/url"
	"path"
	"strings"
)

// parseArxivSearchRequest mirrors the arXiv advanced-search form. Indexed
// term attributes allow any number of search terms.
func parseArxivSearchRequest(start xml.StartElement) IngestRequest {
	query := make(url.Values)
	for _, attr := range start.Attr {
		if attr.Name.Space == "" {
			query.Set(attr.Name.Local, attr.Value)
		}
	}
	query.Set("advanced", "1")
	if query.Get("size") == "" {
		query.Set("size", "50")
	}
	if query.Get("order") == "" {
		query.Set("order", "-announced_date_first")
	}
	if archive := query.Get("classification-physics_archives"); archive != "" && archive != "all" {
		query.Set("classification-physics", "y")
	}
	return IngestRequest{
		Type: "arxiv-search",
		Addr: "https://arxiv.org/search/advanced?" + query.Encode(),
	}
}

// parseArxivPaperRequest accepts only an arXiv HTML paper URL.
func parseArxivPaperRequest(start xml.StartElement) (IngestRequest, error) {
	var addr string
	for _, attr := range start.Attr {
		if attr.Name.Local == "url" {
			addr = attr.Value
		}
	}
	if addr == "" {
		return IngestRequest{}, fmt.Errorf("arxiv-paper tag missing url attribute")
	}
	u, err := url.Parse(addr)
	if err != nil {
		return IngestRequest{}, fmt.Errorf("arxiv-paper tag invalid url: %w", err)
	}
	if u.Scheme != "https" || u.Host != "arxiv.org" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" ||
		path.Clean(u.Path) != u.Path ||
		!strings.HasPrefix(u.Path, "/html/") || len(u.Path) == len("/html/") {
		return IngestRequest{}, fmt.Errorf("arxiv-paper tag url must be https://arxiv.org/html/<paper-id>")
	}
	return IngestRequest{Type: "arxiv-paper", Addr: u.String()}, nil
}
