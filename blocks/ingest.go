package blocks

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/nets"
	"github.com/reusee/tai/pathutil"
)

const TheoryOfIngestBlocks = `
The ingest block lets the model request additional context during a
generation cycle: it emits XML tags describing the desired context; the
generate loop detects the block via ParserState, fetches the requested data,
appends it as user content, and initiates another generation request.
IngestBlockSystemPrompt is itself the theory text for the tag-level
contract — the supported tags, their attributes, the read-only guarantee,
and the tag-order semantics — and it is not repeated here.

The kind is named "ingest" rather than "read" deliberately: "read" collides
with tool names the model has internalized from training, and the collision
produces inertia — the model follows the familiar tool's conventions instead
of this block protocol. An uncommon kind name eliminates the collision.

Symbol-level source fetching belongs to a dedicated kind where one exists:
the codes pipeline teaches go-src — which appends a references report of the
resolved declarations' callers — as the preferred path for Go source and
package information, so ingest keeps whole files, glob discovery, and network
resources. The ingest prompt itself stays language-neutral; see
gotools.TheoryOfGoSrcBlocks for the division of labor.

The block is also the reader that the other kinds defer to. A shell command
that prints file content — cat, head, tail, sed, awk, grep — is a misuse:
shell execution is off by default, so the command may never run, and it
restates what the ingest tags already do — a file read, a whole-file view,
and glob discovery — through a mechanism with weaker checks. The preference
lives in the ingest prompt as a rule and in the shell prompt as a
prohibition, so the model meets it before it emits either kind.

The lsp tag is ingest's language-server extension point: blocks parses the
tag and defines the LSPHandler contract language-neutrally, while a session
with a language server injects a handler — Go sessions attach gopls, see
gotools.TheoryOfGopls, and append the Go-specific lsp tag documentation to
the ingest prompt only when the handler is attached. A session without a
language server resolves a nil handler: the lsp documentation is omitted
from the prompt, and an emitted lsp tag returns an explicit unavailability
error part rather than being silently ignored.

The file tag permits absolute paths as explicit references while rejecting
relative paths that escape the current directory via parent-directory
traversal, balancing flexibility with a basic sanity check. Absolute paths
are resolved relative to the root directory when within it, or read directly
from the filesystem when outside it, so the model can reference files in
system directories like /tmp. The fetch tag supports optional HTTP headers
(user-agent, referer, cookie) so the model can access resources that require
them, but remains read-only (HTTP GET). The glob tag applies the same path
sanity check as the file tag; glob patterns are resolved relative to the
root directory so that doublestar.FilepathGlob searches within the root's
tree rather than the process's current working directory, and a ** segment
that forms a complete path component matches zero or more directories.

Symbolic links are followed: os.Root refuses to resolve symlinks whose
targets lie outside the root, and a model-emitted path or glob passing
through an in-root symlink is an intentional reference, so file reads fall
back to the resolved absolute path and glob matches reached through a
symlink stay listed. The semantics mirror directory traversal's
follow-the-symlink rule (anytexts.TheoryOfReadOnlySymlinks). Static
parent-directory traversal keeps its rejection.

The ingest prompt follows the summary-first stop discipline shared by every
stop-and-wait kind (see TheoryOfSummaryBlocks). At the loop level an ingest
block never completes a round on its own: a round carrying ingest blocks but
no summary block is retried with feedback naming the missing summary, and
the ingest blocks are discarded with the failed attempt and must be
re-emitted together with the summary block (see pipeline.TheoryOfLoops).

Only ingest blocks are consumed from ParserState during context processing;
blocks of other kinds are preserved so they remain available after the
context is provided.
`

const IngestBlockSystemPrompt = `
Ingest Block Kind:

Use the "ingest" kind to request additional context needed to complete the task. When a file needs to be read or a network resource fetched, emit an ingest block. The system will fetch the requested data and provide it as user input for the next generation turn.

**Supported XML Tags:**
- ` + "`<file path=\"...\" />`" + `: Read a local file at the given path. The path should be relative to the project root or absolute.
- ` + "`<fetch addr=\"...\" user-agent=\"...\" referer=\"...\" cookie=\"...\" />`" + `: Fetch content from a network address (HTTP GET). The addr should be a valid URL. The user-agent, referer, and cookie attributes are optional and set the corresponding HTTP headers on the request.
- ` + "`<glob pattern=\"...\" />`" + `: List files matching a glob pattern. The pattern should be relative to the project root or absolute. Returns matching file paths without reading their contents.
- ` + "`<arxiv-search ... />`" + `: Search arXiv papers through the advanced-search interface at https://arxiv.org/search/advanced. See the parameter list below.
- ` + "`<arxiv-paper url=\"...\" />`" + `: Fetch an arXiv paper's HTML content from https://arxiv.org/html/<paper-id>.

**arXiv Search Parameters:**
- The tag attributes become GET query parameters on https://arxiv.org/search/advanced. The advanced=1 parameter is always added; size defaults to 50 and order defaults to -announced_date_first.
- Search terms: terms-0-term and terms-0-field define the first term; an optional terms-0-operator (default AND) may accompany it. For each additional term N=1,2,..., provide terms-N-operator, terms-N-term, and terms-N-field. Operators: AND, OR, NOT. Fields: title, author, abstract, comments, journal_ref, acm_class, msc_class, report_num, paper_id, cross_list_category, doi, orcid, author_id, all.
- Subjects: set classification-computer_science, classification-economics, classification-eess, classification-mathematics, classification-physics, classification-q_biology, classification-q_finance, or classification-statistics to y. Their meanings are Computer Science (cs), Economics (econ), Electrical Engineering and Systems Science (eess), Mathematics (math), Physics, Quantitative Biology (q-bio), Quantitative Finance (q-fin), and Statistics (stat).
- Physics archives: classification-physics_archives accepts all, astro-ph, cond-mat, gr-qc, hep-ex, hep-lat, hep-ph, hep-th, math-ph, nlin, nucl-ex, nucl-th, physics, or quant-ph. A non-all archive also includes the Physics subject.
- Cross-lists: classification-include_cross_list accepts include or exclude.
- Dates: date-filter_by accepts all_dates, past_12, specific_year, or date_range. Use date-year=YYYY for specific_year. Use date-from_date and date-to_date with YYYY, YYYY-MM, or YYYY-MM-DD for date_range. date-date_type accepts submitted_date, submitted_date_first, or announced_date_first.
- Results: abstracts accepts show or hide; size accepts 25, 50, 100, or 200; include_older_versions=y includes older versions; order=-announced_date_first is the advanced form's default order.
- Paper HTML: arxiv-paper requires url="https://arxiv.org/html/<paper-id>". The URL must use HTTPS, host arxiv.org, and a path below /html/; query strings and fragments are not allowed.

**Rules:**
- Prefer ingest blocks over shell blocks for reading files and source code: the ingest block is the intended reader, so a file read, a source read, and a file discovery belong here. A shell reader such as cat, head, tail, sed, awk, or grep prints raw text one round later and is not a substitute. Reserve shell blocks for commands whose output only the command can produce, such as tests and builds.
- The order of XML tags determines the order of context parts in the response.
- Batch requests: put every file, fetch, and glob request you need into a single ingest block — multiple tags, one per line. Also batch arxiv-search and arxiv-paper requests with them. All tags in one block are fetched together in one round, so plan the complete request list before emitting instead of spreading requests across rounds.
- This block is strictly read-only. It must not produce any side effects.
- After the last ingest block's closing line, emit the summary block IMMEDIATELY, then end the response and wait for the system to provide the requested context.
- The ingest block is NOT a completion signal. MUST still emit a summary block in the same round, after the ingest block. Every round must end with a summary block.
- Never end a response on an ingest block, and never stop at its closing line: stopping there omits the mandatory summary block, the response is treated as incomplete, and it is discarded and retried — its blocks are discarded, so the context requests are lost unless re-emitted.
- Do not include ingest blocks alongside change blocks in the same response. If more context is needed, request it first, then emit change blocks in a subsequent response after the context is provided.

**Example use:**
- To read a file: emit an ingest block whose body contains <file path="..." />.
- To fetch a web page with custom headers: emit an ingest block whose body contains <fetch addr="..." user-agent="..." referer="..." cookie="..." />.
- To discover files: emit an ingest block whose body contains <glob pattern="..." />.
- To search arXiv with two terms: emit <arxiv-search terms-0-term="graph neural networks" terms-0-field="all" terms-1-operator="AND" terms-1-term="Hawking, Stephen" terms-1-field="author" classification-computer_science="y" />.
- To fetch paper HTML: emit <arxiv-paper url="https://arxiv.org/html/2612.41457v1" />.
`

// IngestRequest represents a single context request parsed from the block body.
type IngestRequest struct {
	Type      string
	Path      string
	Addr      string
	UserAgent string
	Referer   string
	Cookie    string
	Pattern   string

	// LSP tag fields. Method is the required language-server method; the
	// remaining fields select the query target. Line and Column are
	// 1-based; 0 means absent.
	Method string
	Symbol string
	Query  string
	Line   int
	Column int
}

// LSPQuery carries one language-server query parsed from an lsp tag. The
// query shape is defined by blocks so tag parsing stays language-neutral,
// while the handler implementation is injected by the session (Go sessions
// attach gopls; see gotools.TheoryOfGopls).
type LSPQuery struct {
	// Method is the requested language-server method (e.g. "definition",
	// "references", "hover", "workspace/symbol").
	Method string
	// Path is the file the query targets, relative to the project root or
	// absolute. May be empty for symbol-only queries.
	Path string
	// Symbol names a symbol for symbol-based queries, bare ("Read") or
	// qualified ("Reader.Read").
	Symbol string
	// Query is the free-text search string for workspace/symbol.
	Query string
	// Line and Column locate a position within Path. Both are 1-based;
	// 0 means absent. Handlers convert them to the protocol's 0-based
	// coordinates.
	Line   int
	Column int
}

// LSPHandler answers one language-server query, returning the rendered
// result text. A nil handler means no language server is available in the
// session; fetchIngestRequests then returns an explicit unavailability error
// part for every lsp tag instead of silently ignoring it.
// See TheoryOfIngestBlocks and gotools.TheoryOfGopls.
type LSPHandler func(ctx context.Context, q LSPQuery) (string, error)

// parseIngestBody parses the XML tags in an ingest block body.
func parseIngestBody(body string) ([]IngestRequest, error) {
	decoder := xml.NewDecoder(strings.NewReader(body))
	var requests []IngestRequest
	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "file":
			var path string
			for _, attr := range start.Attr {
				if attr.Name.Local == "path" {
					path = attr.Value
				}
			}
			if path == "" {
				return nil, fmt.Errorf("file tag missing path attribute")
			}
			requests = append(requests, IngestRequest{Type: "file", Path: path})
		case "fetch":
			var addr, userAgent, referer, cookie string
			for _, attr := range start.Attr {
				switch attr.Name.Local {
				case "addr":
					addr = attr.Value
				case "user-agent":
					userAgent = attr.Value
				case "referer":
					referer = attr.Value
				case "cookie":
					cookie = attr.Value
				}
			}
			if addr == "" {
				return nil, fmt.Errorf("fetch tag missing addr attribute")
			}
			requests = append(requests, IngestRequest{
				Type:      "fetch",
				Addr:      addr,
				UserAgent: userAgent,
				Referer:   referer,
				Cookie:    cookie,
			})
		case "glob":
			var pattern string
			for _, attr := range start.Attr {
				if attr.Name.Local == "pattern" {
					pattern = attr.Value
				}
			}
			if pattern == "" {
				return nil, fmt.Errorf("glob tag missing pattern attribute")
			}
			requests = append(requests, IngestRequest{Type: "glob", Pattern: pattern})
		case "arxiv-search":
			requests = append(requests, parseArxivSearchRequest(start))
		case "arxiv-paper":
			paperReq, err := parseArxivPaperRequest(start)
			if err != nil {
				return nil, err
			}
			requests = append(requests, paperReq)
		case "lsp":
			var method, path, symbol, query, lineStr, colStr string
			for _, attr := range start.Attr {
				switch attr.Name.Local {
				case "method":
					method = attr.Value
				case "path":
					path = attr.Value
				case "symbol":
					symbol = attr.Value
				case "query":
					query = attr.Value
				case "line":
					lineStr = attr.Value
				case "column":
					colStr = attr.Value
				}
			}
			if method == "" {
				return nil, fmt.Errorf("lsp tag missing method attribute")
			}
			line := 0
			if lineStr != "" {
				var err error
				line, err = strconv.Atoi(lineStr)
				if err != nil {
					return nil, fmt.Errorf("lsp tag line attribute must be a number: %q", lineStr)
				}
			}
			column := 0
			if colStr != "" {
				var err error
				column, err = strconv.Atoi(colStr)
				if err != nil {
					return nil, fmt.Errorf("lsp tag column attribute must be a number: %q", colStr)
				}
			}
			requests = append(requests, IngestRequest{
				Type:   "lsp",
				Method: method,
				Path:   path,
				Symbol: symbol,
				Query:  query,
				Line:   line,
				Column: column,
			})
		}
	}
	return requests, nil
}

// fetchIngestRequests fetches the requested context and returns parts.
// File read errors and fetch errors are returned as error text parts rather
// than aborting the entire generation, so the model can adapt.
func fetchIngestRequests(ctx context.Context, root *os.Root, httpClient nets.HTTPClient, lsp LSPHandler, requests []IngestRequest) []generators.Part {
	var parts []generators.Part
	for _, req := range requests {
		switch req.Type {
		case "file":
			content, err := readContextFile(root, req.Path)
			if err != nil {
				parts = append(parts, generators.Text(fmt.Sprintf("<context type=\"file\" path=%q>\n[error: %v]\n</context>\n\n", req.Path, err)))
				continue
			}
			parts = append(parts, generators.Text(fmt.Sprintf("<context type=\"file\" path=%q>\n%s\n</context>\n\n", req.Path, content)))
		case "fetch", "arxiv-search", "arxiv-paper":
			content, err := fetchURL(ctx, httpClient, req)
			if err != nil {
				parts = append(parts, generators.Text(fmt.Sprintf("<context type=%q addr=%q>\n[error: %v]\n</context>\n\n", req.Type, req.Addr, err)))
				continue
			}
			parts = append(parts, generators.Text(fmt.Sprintf("<context type=%q addr=%q>\n%s\n</context>\n\n", req.Type, req.Addr, content)))
		case "glob":
			matches, err := globFiles(root, req.Pattern)
			if err != nil {
				parts = append(parts, generators.Text(fmt.Sprintf("<context type=\"glob\" pattern=%q>\n[error: %v]\n</context>\n\n", req.Pattern, err)))
				continue
			}
			parts = append(parts, generators.Text(fmt.Sprintf("<context type=\"glob\" pattern=%q>\n%s\n</context>\n\n", req.Pattern, strings.Join(matches, "\n"))))
		case "lsp":
			label := lspLabel(req)
			if lsp == nil {
				parts = append(parts, generators.Text(fmt.Sprintf("<context type=\"lsp\" method=%q>\n[error: no language server is available in this session; do not emit lsp tags]\n</context>\n\n", label)))
				continue
			}
			text, err := lsp(ctx, LSPQuery{
				Method: req.Method,
				Path:   req.Path,
				Symbol: req.Symbol,
				Query:  req.Query,
				Line:   req.Line,
				Column: req.Column,
			})
			if err != nil {
				parts = append(parts, generators.Text(fmt.Sprintf("<context type=\"lsp\" method=%q>\n[error: %v]\n</context>\n\n", label, err)))
				continue
			}
			parts = append(parts, generators.Text(fmt.Sprintf("<context type=\"lsp\" method=%q>\n%s\n</context>\n\n", label, text)))
		}
	}
	return parts
}

// lspLabel builds the display label of an lsp request for its context part:
// the method plus its primary target (symbol, query, or path position).
func lspLabel(req IngestRequest) string {
	label := req.Method
	switch {
	case req.Symbol != "":
		label += " " + req.Symbol
	case req.Query != "":
		label += " " + req.Query
	case req.Path != "":
		label += " " + req.Path
		if req.Line > 0 {
			label += fmt.Sprintf(":%d", req.Line)
			if req.Column > 0 {
				label += fmt.Sprintf(":%d", req.Column)
			}
		}
	}
	return label
}

// FetchIngestBlock computes the user-content parts of one ingest block
// without side effects: it parses the block body and fetches the
// requested context. A malformed body yields an error-text part rather
// than an error, so the model can correct the block in the next round.
// The per-block shape is what makes the fetch prefetchable at parse
// time; the caller appends the parts to the state in block order. See
// TheoryOfIngestBlocks and components.TheoryOfReadOnlyPrefetch.
func FetchIngestBlock(
	block Block,
	ctx context.Context,
	root *os.Root,
	httpClient nets.HTTPClient,
	lsp LSPHandler,
) ([]generators.Part, error) {
	requests, parseErr := parseIngestBody(block.Body)
	if parseErr != nil {
		return []generators.Part{
			generators.Text(fmt.Sprintf("[ingest block parse error: %v]\n\n", parseErr)),
		}, nil
	}
	return fetchIngestRequests(ctx, root, httpClient, lsp, requests), nil
}

// readContextFile reads a local file at the given path. Absolute paths are
// permitted because they represent explicit, intentional references by the
// model. Relative paths containing parent-directory traversal are rejected as
// a sanity check against accidental escapes. The check distinguishes ".."
// (parent directory) and "../"-prefixed paths from names that merely start with
// two dots (e.g., "..hidden", "..."). Absolute paths are resolved relative to
// the root directory when within it, or read directly from the filesystem when
// outside it, so the model can reference files in system directories like /tmp.
// Relative paths are read through the root; when the root refuses the path
// because a symlink in it resolves outside the root, the read falls back to
// the resolved absolute path: a symlink is an intentional reference, so its
// target is read like an absolute path. See TheoryOfIngestBlocks.
func readContextFile(root *os.Root, path string) (string, error) {
	if !filepath.IsAbs(path) {
		cleaned := filepath.Clean(path)
		if pathutil.EscapesDir(cleaned) {
			return "", fmt.Errorf("path escapes current directory: %s", path)
		}
	}
	if filepath.IsAbs(path) {
		// os.Root methods reject absolute paths, so convert to a
		// root-relative path when the absolute path is within the root,
		// or fall back to os.ReadFile for paths outside the root.
		// See TheoryOfIngestBlocks.
		rootDir, err := filepath.Abs(root.Name())
		if err != nil {
			return "", err
		}
		rel, relErr := filepath.Rel(rootDir, path)
		if relErr == nil && !pathutil.EscapesDir(filepath.Clean(rel)) {
			content, contentErr := root.ReadFile(rel)
			if contentErr == nil {
				return string(content), nil
			}
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return "", readErr
		}
		return string(content), nil
	}
	content, err := root.ReadFile(path)
	if err != nil {
		// os.Root refuses to resolve symlinks whose targets lie outside
		// the root; a symlink is an intentional reference, so its target
		// is read from the resolved absolute path. See
		// anytexts.TheoryOfReadOnlySymlinks.
		rootDir, absErr := filepath.Abs(root.Name())
		if absErr != nil {
			return "", err
		}
		content, err = os.ReadFile(filepath.Join(rootDir, path))
		if err != nil {
			return "", err
		}
	}
	return string(content), nil
}

func globFiles(root *os.Root, pattern string) ([]string, error) {
	if !filepath.IsAbs(pattern) {
		cleaned := filepath.Clean(pattern)
		if pathutil.EscapesDir(cleaned) {
			return nil, fmt.Errorf("pattern escapes current directory: %s", pattern)
		}
	}
	// Resolve the pattern relative to the root directory so that
	// doublestar.FilepathGlob searches within the root's tree,
	// not the process's current working directory. See TheoryOfReadBlocks.
	rootDir, err := filepath.Abs(root.Name())
	if err != nil {
		return nil, err
	}
	searchPattern := pattern
	if !filepath.IsAbs(pattern) {
		searchPattern = filepath.Join(rootDir, pattern)
	}
	// doublestar.FilepathGlob unifies glob expansion with native ** support.
	// WithFilesOnly excludes directories.
	// See TheoryOfPatternMatching in anytexts/code_provider.go.
	matches, err := doublestar.FilepathGlob(searchPattern, doublestar.WithFilesOnly())
	if err != nil {
		return nil, err
	}
	// Filter matches to those within the root. Convert absolute paths
	// to root-relative paths for the stat check, since os.Root methods
	// do not accept absolute paths. See TheoryOfReadBlocks.
	var filtered []string
	for _, m := range matches {
		relPath := m
		if filepath.IsAbs(m) {
			rel, relErr := filepath.Rel(rootDir, m)
			if relErr != nil || pathutil.EscapesDir(filepath.Clean(rel)) {
				continue
			}
			relPath = rel
		}
		if _, statErr := root.Stat(relPath); statErr == nil {
			filtered = append(filtered, m)
			continue
		}
		// os.Root refuses to resolve symlinks whose targets lie outside
		// the root; a match reached through an in-root symlink stays
		// listed when the absolute path exists.
		if _, statErr := os.Stat(m); statErr == nil {
			filtered = append(filtered, m)
		}
	}
	return filtered, nil
}

func fetchURL(ctx context.Context, httpClient nets.HTTPClient, req IngestRequest) (string, error) {
	httpReq, err := http.NewRequestWithContext(ctx, "GET", req.Addr, nil)
	if err != nil {
		return "", err
	}
	if req.UserAgent != "" {
		httpReq.Header.Set("User-Agent", req.UserAgent)
	}
	if req.Referer != "" {
		httpReq.Header.Set("Referer", req.Referer)
	}
	if req.Cookie != "" {
		httpReq.Header.Set("Cookie", req.Cookie)
	}
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(body), nil
}
