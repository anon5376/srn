package web

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"

	"srn/internal/ident"
)

const SiteManifestFile = ".well-known/agent.json"
const maxManifestPages = 1000
const maxTitleFile = 1 << 20

type Manifest struct {
	Version     int               `json:"srn_agent"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Host        string            `json:"host"`
	Index       *bool             `json:"index,omitempty"`
	MaxPages    int               `json:"max_pages,omitempty"`
	Pages       []ManifestPage    `json:"pages"`
	Services    []ManifestService `json:"services,omitempty"`
}
type ManifestPage struct {
	Path     string `json:"path"`
	Title    string `json:"title,omitempty"`
	Markdown string `json:"markdown"`
}
type ManifestService struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Schemas     []string `json:"schemas,omitempty"`
	Caps        []string `json:"caps,omitempty"`
}

func regularSiteFile(root *os.Root, name string) bool {
	st, err := root.Stat(name)
	return err == nil && st.Mode().IsRegular()
}

// Stat before open so a named pipe in a static site isn't opened as a page.
func smallSiteFile(root *os.Root, name string) []byte {
	st, err := root.Stat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxTitleFile {
		return nil
	}
	f, err := root.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxTitleFile+1))
	if err != nil || len(b) > maxTitleFile {
		return nil
	}
	return b
}

func sitePath(name string) string {
	return (&url.URL{Path: "/" + name}).EscapedPath()
}

func BuildManifest(dir string, host ident.ID) (*Manifest, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	id := HostID(host)
	m := &Manifest{Version: 1, Host: id, Name: id, Pages: []ManifestPage{}}
	add := func(name string) {
		ext := strings.ToLower(path.Ext(name))
		isMD := ext == ".md" || ext == ".markdown"
		twin := strings.TrimSuffix(name, path.Ext(name)) + ".md"
		if !regularSiteFile(root, twin) && regularSiteFile(root, strings.TrimSuffix(name, path.Ext(name))+".markdown") {
			twin = strings.TrimSuffix(name, path.Ext(name)) + ".markdown"
		}
		p := ManifestPage{Path: sitePath(name)}
		if path.Base(name) == "index.html" {
			p.Path = strings.TrimSuffix(p.Path, "index.html")
		}
		if isMD {
			p.Markdown = p.Path
		} else if regularSiteFile(root, twin) {
			p.Markdown = sitePath(twin)
		} else {
			p.Markdown = withFormatMD(p.Path)
		}
		if b := smallSiteFile(root, name); b != nil {
			pageURL := "srn://" + id + p.Path
			if isMD {
				p.Title = ParseMarkdown(string(b), pageURL).Title
			} else {
				page := ConvertHTML(b, pageURL)
				p.Title = page.Title
				if p.Path == "/" {
					if page.Title != "" {
						m.Name = page.Title
					}
					m.Description = page.Description
				}
			}
		}
		m.Pages = append(m.Pages, p)
	}
	// Reserve the home page even when the page cap is reached before "index.html".
	if regularSiteFile(root, "index.html") {
		add("index.html")
	}
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == "." {
			return nil
		}
		if strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() || name == "index.html" {
			return nil
		}
		ext := path.Ext(name)
		switch strings.ToLower(ext) {
		case ".md", ".markdown":
			stem := strings.TrimSuffix(name, ext)
			if regularSiteFile(root, stem+".html") || regularSiteFile(root, stem+".htm") {
				return nil
			}
		case ".html", ".htm":
		default:
			return nil
		}
		if regularSiteFile(root, name) {
			add(name)
		}
		if len(m.Pages) >= maxManifestPages {
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	applySiteManifest(m, smallSiteFile(root, SiteManifestFile))
	sort.SliceStable(m.Pages, func(i, j int) bool { return m.Pages[i].Path < m.Pages[j].Path })
	return m, nil
}

// Decode only the fields the site controls. Keep the generated manifest intact on parse failure.
func applySiteManifest(m *Manifest, b []byte) {
	var site struct {
		Name, Description *string
		Index             *bool
		MaxPages          int `json:"max_pages"`
		Pages             []ManifestPage
		Services          []ManifestService
	}
	if json.Unmarshal(b, &site) != nil {
		return
	}
	if site.Name != nil {
		m.Name = *site.Name
	}
	if site.Description != nil {
		m.Description = *site.Description
	}
	m.Index, m.MaxPages, m.Services = site.Index, site.MaxPages, site.Services
	if site.Pages == nil {
		return
	}
	m.Pages = []ManifestPage{}
	for _, p := range site.Pages {
		if !localPagePath(p.Path) || (p.Markdown != "" && !localPagePath(p.Markdown)) {
			continue
		}
		if p.Markdown == "" {
			p.Markdown = withFormatMD(p.Path)
		}
		m.Pages = append(m.Pages, p)
		if len(m.Pages) == maxManifestPages {
			break
		}
	}
}

// withFormatMD adds format=md to a local path's query.
func withFormatMD(p string) string {
	u, err := url.ParseRequestURI(p)
	if err != nil {
		return p
	}
	q := u.Query()
	q.Set("format", "md")
	u.RawQuery = q.Encode()
	return u.RequestURI()
}

func localPagePath(s string) bool {
	u, err := url.ParseRequestURI(s)
	return err == nil && u.Host == "" && validTarget(s) && !strings.HasPrefix(s, "//") && !strings.ContainsAny(s, "\\#")
}
