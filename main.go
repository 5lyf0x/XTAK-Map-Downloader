package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, e error) {
	w.WriteHeader(400)
	reply(w, map[string]string{"error": e.Error()})
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024*1024)).Decode(v)
}
func (a *App) handler(host string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		if r.Host != host {
			http.Error(w, "invalid host", 403)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			p := r.URL.Path
			if p == "/" {
				p = "/index.html"
			}
			if p != "/index.html" && p != "/app.js" && p != "/style.css" {
				http.NotFound(w, r)
				return
			}
			b, e := assets.ReadFile("web" + p)
			if e != nil {
				http.NotFound(w, r)
				return
			}
			switch filepath.Ext(p) {
			case ".html":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
			case ".js":
				w.Header().Set("Content-Type", "application/javascript")
			case ".css":
				w.Header().Set("Content-Type", "text/css")
			}
			_, _ = w.Write(b)
			return
		}
		if r.Header.Get("X-XTAK-Token") != a.token {
			http.Error(w, "unauthorized", 403)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+host {
			http.Error(w, "invalid origin", 403)
			return
		}
		// Serialize state-mutating HTTP operations and database reads against migration start.
		if r.Method == "POST" || r.URL.Path == "/api/failures" {
			a.requestMu.Lock()
			defer a.requestMu.Unlock()
		}
		a.mu.Lock()
		moving := a.migrating
		importing := a.importing
		recovering := a.importRecovery
		unavailable := a.libraryError()
		a.mu.Unlock()
		if (importing || recovering) && ((r.Method == "POST" && r.URL.Path != "/api/cancel-import" && !(recovering && r.URL.Path == "/api/quit")) || r.URL.Path == "/api/failures") {
			fail(w, fmt.Errorf("map import running or restart required for recovery"))
			return
		}
		if moving && ((r.Method == "POST" && r.URL.Path != "/api/cancel-move") || r.URL.Path == "/api/failures") {
			fail(w, fmt.Errorf("library migration running"))
			return
		}
		if unavailable != nil {
			switch r.URL.Path {
			case "/api/queue", "/api/extend-map", "/api/job", "/api/export", "/api/import-map", "/api/import-plan", "/api/start-import", "/api/failures", "/api/export-space":
				fail(w, unavailable)
				return
			}
		}
		if r.Method == "GET" {
			switch r.URL.Path {
			case "/api/state":
				a.mu.Lock()
				defer a.mu.Unlock()
				if a.exporting {
					a.exportProgress.Elapsed = time.Since(a.exportStarted).Seconds()
				}
				reply(w, map[string]any{"state": a.state, "active": a.active, "exporting": a.exporting, "exportStatus": a.exportStatus, "exportProgress": a.exportProgress, "moving": a.migrating, "importing": a.importing, "importProgress": a.importProgress, "importRecovery": a.importRecovery, "moveProgress": a.moveProgress, "libraryError": func() string {
					if e := a.libraryError(); e != nil {
						return e.Error()
					}
					return ""
				}()})
			case "/api/regions":
				a.mu.Lock()
				defer a.mu.Unlock()
				reply(w, append(append([]Feature{}, a.regions...), a.state.Custom...))
			case "/api/drives":
				reply(w, drives())
			case "/api/portable-devices":
				a.mu.Lock()
				busy := a.exporting
				a.mu.Unlock()
				if busy {
					fail(w, fmt.Errorf("export running"))
					return
				}
				devices, err := portableDevices()
				if err != nil {
					fail(w, err)
					return
				}
				reply(w, map[string]any{"devices": devices, "remembered": a.readDestinations()})
			case "/api/library-capacity":
				reply(w, a.libraryCapacitySnapshot())
			case "/api/storage":
				a.mu.Lock()
				jobs := make([]Job, 0, len(a.state.Jobs))
				for _, j := range a.state.Jobs {
					jobs = append(jobs, *j)
				}
				a.mu.Unlock()
				snapshot := mapStorageSnapshot(jobs)
				// Preserve the historical API for explicit callers, but the polling UI opts out.
				if r.URL.Query().Get("capacity") != "0" {
					snapshot.Capacity = a.libraryCapacitySnapshot().Capacity
				}
				a.annotateStorage(&snapshot, jobs)
				reply(w, snapshot)
			case "/api/failures":
				a.mu.Lock()
				j := a.job(r.URL.Query().Get("id"))
				if j == nil {
					a.mu.Unlock()
					fail(w, fmt.Errorf("job not found"))
					return
				}
				path := j.Path
				a.mu.Unlock()
				offset, err := strconv.Atoi(r.URL.Query().Get("offset"))
				if r.URL.Query().Get("offset") == "" {
					offset = 0
					err = nil
				}
				if err != nil || offset < 0 {
					fail(w, fmt.Errorf("invalid offset"))
					return
				}
				data, err := readFailures(path, offset)
				if err != nil {
					fail(w, err)
					return
				}
				reply(w, data)
			case "/api/sourcexml":
				a.mu.Lock()
				defer a.mu.Unlock()
				s, ok := a.source(r.URL.Query().Get("id"))
				if !ok {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/xml")
				w.Header().Set("Content-Disposition", `attachment; filename="source.xml"`)
				_, _ = w.Write(s.xml())
			default:
				http.NotFound(w, r)
			}
			return
		}
		if r.Method != "POST" {
			http.Error(w, "method", 405)
			return
		}
		var e error
		switch r.URL.Path {
		case "/api/importxml":
			var p struct{ XML []string }
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				results := []string{}
				for _, raw := range p.XML {
					s, err := parseXML([]byte(raw))
					if err != nil {
						results = append(results, "Rejected: "+err.Error())
						continue
					}
					if _, ok := a.source(s.ID); ok {
						results = append(results, "Duplicate: "+s.Name)
						continue
					}
					a.state.Sources = append(a.state.Sources, s)
					results = append(results, "Imported: "+s.Name)
				}
				e = a.save()
				a.mu.Unlock()
				if e == nil {
					reply(w, map[string]any{"results": results})
					return
				}
			}
		case "/api/source":
			var p struct {
				Source Source
				OldID  string
			}
			if e = decode(w, r, &p); e == nil {
				var s Source
				s, e = validateSource(p.Source)
				if e == nil {
					a.mu.Lock()
					if p.OldID != s.ID {
						if _, ok := a.source(s.ID); ok {
							e = fmt.Errorf("duplicate source")
						}
					}
					if e == nil {
						found := false
						for i, v := range a.state.Sources {
							if v.ID == p.OldID || v.ID == s.ID {
								a.state.Sources[i] = s
								found = true
								break
							}
						}
						if !found {
							a.state.Sources = append(a.state.Sources, s)
						}
						e = a.save()
					}
					a.mu.Unlock()
				}
			}
		case "/api/remove-source":
			var p struct{ ID string }
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				for i, v := range a.state.Sources {
					if v.ID == p.ID {
						a.state.Sources = append(a.state.Sources[:i], a.state.Sources[i+1:]...)
						break
					}
				}
				e = a.save()
				a.mu.Unlock()
			}
		case "/api/test-source":
			var p struct{ Source Source }
			if e = decode(w, r, &p); e == nil {
				var s Source
				s, e = validateSource(p.Source)
				if e == nil {
					if !s.Allowed {
						e = fmt.Errorf("confirm provider authorization before test")
					} else {
						z := s.Min
						if z < 5 && s.Max >= 5 {
							z = 5
						}
						pt := xy(Point{-118, 34}, z)
						v := fetch(r.Context(), s, Tile{z, int64(pt[0]), int64(pt[1])})
						e = v.Err
						if e == nil {
							reply(w, map[string]any{"message": fmt.Sprintf("Valid %s 256×256 tile (%d bytes)", s.Format, len(v.Data))})
							return
						}
					}
				}
			}
		case "/api/custom":
			var p struct {
				Name   string
				Points []Point
			}
			if e = decode(w, r, &p); e == nil {
				var f Feature
				f, e = validCustom(p.Name, p.Points)
				if e == nil {
					a.mu.Lock()
					for _, v := range append(append([]Feature{}, a.regions...), a.state.Custom...) {
						if strings.EqualFold(v.Properties.Name, f.Properties.Name) {
							e = fmt.Errorf("region name already exists")
							break
						}
					}
					if e == nil {
						a.state.Custom = append(a.state.Custom, f)
						e = a.save()
					}
					a.mu.Unlock()
				}
			}
		case "/api/estimate":
			var p struct {
				Regions []string
				Lo, Hi  int
				KB      float64
			}
			if e = decode(w, r, &p); e == nil {
				e = validZoom(p.Lo, p.Hi)
				if e == nil {
					a.mu.Lock()
					fs := []Feature{}
					for _, id := range p.Regions {
						if f, ok := a.region(id); ok {
							fs = append(fs, f)
						} else {
							e = fmt.Errorf("unknown region")
						}
					}
					a.mu.Unlock()
					if e == nil {
						total := 0.
						for _, f := range fs {
							total += estimate(f, p.Lo, p.Hi)
						}
						reply(w, map[string]any{"tiles": total, "bytes": total * p.KB * 1000, "approximate": p.Hi > 13})
						return
					}
				}
			}
		case "/api/queue":
			var p struct {
				Regions []string
				Maps    []struct {
					ID     string
					Lo, Hi int
				}
				Mode        string
				LinkImports map[string]string
			}
			if e = decode(w, r, &p); e == nil {
				if len(p.Regions) == 0 || len(p.Maps) == 0 {
					e = fmt.Errorf("select regions and sources")
				} else {
					a.mu.Lock()
					if a.exporting {
						e = fmt.Errorf("export running")
					} else {
						msgs := []string{}
						for _, id := range p.Regions {
							f, ok := a.region(id)
							if !ok {
								msgs = append(msgs, "Unknown region: "+id)
								continue
							}
							for _, m := range p.Maps {
								s, ok := a.source(m.ID)
								if !ok {
									msgs = append(msgs, "Unknown source")
									continue
								}
								var err error
								if id := p.LinkImports[f.ID+":"+s.ID]; id != "" {
									j := a.job(id)
									if j == nil || !j.imported() || j.Region.ID != f.ID || !samePath(j.Path, mapPath(a.state.Library, f, s)) {
										err = fmt.Errorf("import association no longer matches this region and map path")
									} else {
										_, err = a.extendImported(j, s, m.Lo, m.Hi, p.Mode)
									}
								} else {
									_, err = a.addJob(f, s, m.Lo, m.Hi, p.Mode)
								}
								if err != nil {
									msgs = append(msgs, f.Properties.Name+" / "+s.Name+": "+err.Error())
								} else {
									msgs = append(msgs, "Queued: "+f.Properties.Name+" / "+s.Name)
								}
							}
						}
						e = a.save()
						a.mu.Unlock()
						a.notify()
						if e == nil {
							reply(w, map[string]any{"results": msgs})
							return
						}
						fail(w, e)
						return
					}
					a.mu.Unlock()
				}
			}
		case "/api/extend-map":
			var p struct {
				ID, SourceID, Mode string
				Lo, Hi             int
				Confirm            bool
			}
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				j := a.job(p.ID)
				s, ok := a.source(p.SourceID)
				if !p.Confirm {
					e = fmt.Errorf("confirm that existing tiles and provider represent the same map and row scheme")
				} else if !ok {
					e = fmt.Errorf("source not found")
				} else {
					_, e = a.extendImported(j, s, p.Lo, p.Hi, p.Mode)
					if e == nil {
						e = a.save()
					}
				}
				a.mu.Unlock()
				if e == nil {
					a.notify()
				}
			}
		case "/api/job":
			var p struct {
				ID, Action string
				Tiles      []Tile
			}
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				if a.exporting {
					e = fmt.Errorf("export running")
				} else if j := a.job(p.ID); j != nil {
					switch p.Action {
					case "pause":
						if a.active == j.ID && a.cancel != nil {
							a.cancel()
						} else if j.Status == "Queued" {
							j.Status = "Paused"
						}
					case "resume", "retry":
						if j.Status != "Downloading" && j.Status != "Queued" {
							if s, ok := a.source(j.providerID()); !ok || !s.Allowed {
								e = fmt.Errorf("source not currently authorized")
							} else {
								if !j.imported() {
									j.Source = s
								}
								j.RetryTiles = nil
								j.PartialAccepted = false
								j.Status = "Queued"
								j.Message = "Resuming"
							}
						}
					case "retry-selected", "accept-partial":
						if j.Status != "Incomplete" || a.active == j.ID {
							e = fmt.Errorf("finish the current download first")
							break
						}
						if p.Action == "accept-partial" {
							j.PartialAccepted = true
							j.Message = "Partial coverage accepted; unresolved tiles retained"
							break
						}
						if s, ok := a.source(j.providerID()); !ok || !s.Allowed {
							e = fmt.Errorf("source not currently authorized")
							break
						}
						if e = validateSelection(j.Path, p.Tiles); e != nil {
							break
						}
						j.RetryTiles = append([]Tile(nil), p.Tiles...)
						j.PartialAccepted = false
						j.Status = "Queued"
						j.Message = "Retrying selected unresolved tiles"
					case "delete":
						if j.Status == "Downloading" || j.Status == "Queued" {
							e = fmt.Errorf("pause before deleting")
						} else {
							if err := os.Remove(j.Path); err != nil && !os.IsNotExist(err) {
								e = err
							} else {
								for i, v := range a.state.Jobs {
									if v.ID == j.ID {
										a.state.Jobs = append(a.state.Jobs[:i], a.state.Jobs[i+1:]...)
										break
									}
								}
							}
						}
					default:
						e = fmt.Errorf("unknown action")
					}
				} else {
					e = fmt.Errorf("job not found")
				}
				if e == nil {
					e = a.save()
				}
				a.mu.Unlock()
				a.notify()
			}
		case "/api/pause-all":
			a.mu.Lock()
			if a.cancel != nil {
				a.cancel()
			}
			for _, j := range a.state.Jobs {
				if j.Status == "Queued" {
					j.Status = "Paused"
				}
			}
			e = a.save()
			a.mu.Unlock()
		case "/api/move-plan":
			var p struct{ Path string }
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				plan, _, err := a.planMove(p.Path, false)
				a.mu.Unlock()
				if err != nil {
					plan.Error = err.Error()
				}
				reply(w, plan)
				return
			}
		case "/api/move-library":
			var p struct {
				Path          string
				Keep, Confirm bool
			}
			if e = decode(w, r, &p); e == nil {
				if !p.Confirm {
					e = fmt.Errorf("confirm library relocation")
				} else {
					e = a.startMove(p.Path, p.Keep)
				}
			}
		case "/api/cancel-move":
			a.mu.Lock()
			if !a.migrating || a.moveCancel == nil || !a.moveProgress.CanCancel {
				e = fmt.Errorf("migration cannot be cancelled now")
			} else {
				a.moveCancel()
				a.moveProgress.CanCancel = false
			}
			a.mu.Unlock()
		case "/api/relink-library":
			var p struct {
				Path    string
				Confirm bool
			}
			if e = decode(w, r, &p); e == nil {
				if !p.Confirm {
					e = fmt.Errorf("confirm original library location")
				} else {
					e = a.relinkLibrary(p.Path)
				}
			}
		case "/api/retry-library":
			a.mu.Lock()
			e = a.libraryError()
			a.mu.Unlock()
			if e == nil {
				a.notify()
			}
		case "/api/map-style":
			var p struct{ Style string }
			if e = decode(w, r, &p); e == nil {
				if !validMapStyle(p.Style) {
					e = fmt.Errorf("unknown map style")
				} else {
					a.mu.Lock()
					old := a.state.MapStyle
					a.state.MapStyle = p.Style
					e = a.save()
					if e != nil {
						a.state.MapStyle = old
					}
					a.mu.Unlock()
				}
			}
		case "/api/settings":
			var p struct {
				Library          string
				AutoResume, Dark bool
			}
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				if p.Library != a.state.Library {
					if len(a.state.Jobs) > 0 {
						e = fmt.Errorf("use Move Map Library to relocate registered maps")
					} else if !filepath.IsAbs(p.Library) {
						e = fmt.Errorf("absolute library path required")
					} else {
						e = os.MkdirAll(p.Library, 0755)
						if e == nil {
							if !disjoint(a.dir, p.Library) {
								e = fmt.Errorf("library cannot overlap profile")
							} else if !disjoint(a.state.Library, p.Library) {
								e = fmt.Errorf("choose a separate folder")
							} else if xs, err := os.ReadDir(p.Library); err != nil || len(xs) != 0 {
								e = fmt.Errorf("choose an empty folder")
							} else if a.libraryID == "" {
								e = fmt.Errorf("locate the original library first")
							} else if e = cleanExisting(p.Library); e == nil {
								e = exclusiveText(filepath.Join(p.Library, libraryMarker), a.libraryID)
								if e == nil {
									a.state.Library = p.Library
								}
							}
						}
					}
				}
				if e == nil {
					a.state.AutoResume = p.AutoResume
					a.state.Dark = p.Dark
					e = a.save()
				}
				a.mu.Unlock()
			}
		case "/api/destination-browse":
			var p struct {
				Mode, Path, Create string
				Portable           PortablePath
			}
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				busy := a.exporting
				a.mu.Unlock()
				if busy {
					e = fmt.Errorf("export running")
				} else {
					var result FolderListing
					if p.Mode == "mtp" {
						result, e = portableBrowse(p.Portable, p.Create)
					} else if p.Mode == "usb" || p.Mode == "zip" || p.Mode == "library" {
						result, e = localBrowse(p.Path, p.Create)
					} else {
						e = fmt.Errorf("invalid destination mode")
					}
					if e == nil {
						reply(w, result)
						return
					}
				}
			}
		case "/api/destination-remember":
			var p PortablePath
			if e = decode(w, r, &p); e == nil {
				raw, _ := json.Marshal(p)
				if _, e = parsePortablePath(string(raw)); e == nil {
					e = a.rememberDestination(p)
				}
			}
		case "/api/export-space":
			var p struct {
				IDs        []string
				Path, Mode string
			}
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				jobs := []Job{}
				seen := map[string]bool{}
				for _, id := range p.IDs {
					if seen[id] {
						continue
					}
					seen[id] = true
					if j := a.job(id); j != nil {
						jobs = append(jobs, *j)
					} else {
						e = fmt.Errorf("map not found")
						break
					}
				}
				a.mu.Unlock()
				if e == nil {
					reply(w, estimateDestination(jobs, p.Path, p.Mode))
					return
				}
			}
		case "/api/export":
			var p struct {
				IDs                []string
				Path, Mode         string
				Partial, Overwrite bool
			}
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				if a.active != "" || a.exporting {
					e = fmt.Errorf("pause active downloads before exporting")
				} else if p.Mode != "mtp" && !filepath.IsAbs(p.Path) {
					e = fmt.Errorf("enter absolute export path")
				} else if len(p.IDs) == 0 {
					e = fmt.Errorf("select maps")
				} else {
					jobs := []Job{}
					seen := map[string]bool{}
					for _, id := range p.IDs {
						if seen[id] {
							continue
						}
						seen[id] = true
						j := a.job(id)
						if j == nil || j.Status == "Queued" || (!p.Partial && j.Status != "Complete" && !(j.Status == "Incomplete" && j.PartialAccepted)) {
							e = fmt.Errorf("select completed maps or explicitly allow partial export")
							break
						}
						jobs = append(jobs, *j)
					}
					if e == nil && p.Mode == "zip" && !p.Overwrite {
						if _, er := os.Stat(p.Path); er == nil {
							e = fmt.Errorf("ZIP already exists; confirm replacement")
						}
					}
					if e == nil && (p.Mode == "usb" || p.Mode == "mtp") && !p.Overwrite {
						e = fmt.Errorf("confirm same-name map file replacement")
					}
					if e == nil && p.Mode != "zip" && p.Mode != "usb" && p.Mode != "mtp" {
						e = fmt.Errorf("invalid export mode")
					}
					if e == nil {
						a.exporting = true
						a.exportStarted = time.Now()
						a.exportStatus = "Verifying selected maps"
						ctx, cancel := context.WithCancel(context.Background())
						a.exportCancel = cancel
						a.exportProgress = ExportProgress{Mode: p.Mode, Phase: "Preparing", Count: len(jobs), CanCancel: true, ETA: -1, StreamHash: true}
						t := &exportTracker{ctx: ctx, app: a, p: a.exportProgress, start: time.Now()}

						go func() {
							err := t.init(jobs)
							if err == nil {
								if s := estimateDestination(jobs, p.Path, p.Mode); s.Error != "" {
									err = fmt.Errorf("%s", s.Error)
								}
							}
							var m Manifest
							var paths map[string]string
							if err == nil {
								m, paths, err = groupRecords(jobs, t)
							}
							if err == nil {
								if s := estimateDestination(jobs, p.Path, p.Mode); s.Error != "" {
									err = fmt.Errorf("%s", s.Error)
								} else if p.Mode == "zip" {
									err = writeZip(p.Path, m, paths, t)
								} else if p.Mode == "mtp" {
									err = writePortable(p.Path, m, paths, t)
								} else {
									err = writeUSB(p.Path, m, paths, t)
								}
							}
							t.releaseGuards()
							a.mu.Lock()
							a.exporting = false
							cancel()
							a.exportCancel = nil
							t.p.CanCancel = false
							t.p.Elapsed = time.Since(t.start).Seconds()
							t.p.Rate = 0
							t.p.ETA = -1
							if err != nil && (ctx.Err() != nil && t.p.Phase != "Finalizing") && a.exportStatus == "Cancelling export" {
								t.p.Phase = "Cancelled"
								a.exportStatus = "Export cancelled — existing map files retained"
							} else if err != nil {
								t.p.Phase = "Failed"
								a.exportStatus = "Export failed: " + err.Error()
							} else {
								t.p.Phase = "Complete"
								if p.Mode == "mtp" {
									dest, _ := parsePortablePath(p.Path)
									a.exportStatus = "Export complete: Android / " + strings.Join(dest.Parts, " / ")
								} else {
									a.exportStatus = "Export complete: " + p.Path
								}
							}
							a.exportProgress = t.p
							a.mu.Unlock()
							a.notify()
						}()
					}
				}
				a.mu.Unlock()
			}
		case "/api/cancel-export":
			a.mu.Lock()
			if !a.exporting || a.exportCancel == nil || !a.exportProgress.CanCancel {
				e = fmt.Errorf("export cannot be cancelled at this stage")
			} else {
				a.exportStatus = "Cancelling export"
				a.exportCancel()
				a.exportProgress.CanCancel = false
			}
			a.mu.Unlock()
		case "/api/import-plan":
			var p ImportRequest
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				if a.active != "" || a.exporting || a.migrating || a.importing {
					e = fmt.Errorf("pause downloads and exports first")
					a.mu.Unlock()
				} else {
					a.importing = true
					a.mu.Unlock()
					var s importSpec
					s, e = a.importSpecMode(p, r.Context(), true)
					a.mu.Lock()
					a.importing = false
					a.mu.Unlock()
					a.notify()
					if e == nil {
						reply(w, s.plan)
					}
				}
				if e == nil {
					return
				}
			}
		case "/api/start-import":
			var p ImportRequest
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				e = a.startImport(p)
				a.mu.Unlock()
			}
		case "/api/cancel-import":
			a.mu.Lock()
			if !a.importing || a.importCancel == nil || !a.importProgress.CanCancel {
				e = fmt.Errorf("import cannot be cancelled at this stage")
			} else {
				a.importCancel()
				a.importProgress.CanCancel = false
			}
			a.mu.Unlock()
		case "/api/import-map":
			var p struct {
				Path, Region, Name, Scheme, SourceID string
				Confirm                              bool
			}
			if e = decode(w, r, &p); e == nil {
				a.mu.Lock()
				if a.active != "" || a.exporting {
					e = fmt.Errorf("pause downloads before importing")
				} else if !filepath.IsAbs(p.Path) {
					e = fmt.Errorf("absolute MBTiles path required")
				} else if f, ok := a.region(p.Region); !ok {
					e = fmt.Errorf("unknown region")
				} else {
					if p.SourceID != "" && !p.Confirm {
						e = fmt.Errorf("confirm imported map and provider compatibility")
					} else {
						e = a.importMapWithSource(f, p.Path, p.Name, p.Scheme, p.SourceID)
					}
				}
				a.mu.Unlock()
			}
		case "/api/quit":
			a.mu.Lock()
			if a.exporting {
				e = fmt.Errorf("export running")
			} else {
				a.stopping = true
				if a.cancel != nil {
					a.cancel()
				}
				go func() { time.Sleep(500 * time.Millisecond); close(a.closed) }()
			}
			a.mu.Unlock()
		default:
			http.NotFound(w, r)
			return
		}
		if e != nil {
			fail(w, e)
			return
		}
		reply(w, map[string]bool{"ok": true})
	})
}
func (a *App) importMap(f Feature, path, name, scheme string) error {
	return a.importMapWithSource(f, path, name, scheme, "")
}
func (a *App) importMapWithSource(f Feature, path, name, scheme, sourceID string) error {
	if !strings.EqualFold(filepath.Ext(path), ".mbtiles") {
		return fmt.Errorf("select .mbtiles file")
	}
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	if safeName(name) != name {
		return fmt.Errorf("invalid map name")
	}
	if scheme != "tms" && scheme != "xyz" {
		return fmt.Errorf("choose row scheme")
	}
	s := Source{ID: "import-" + shortID(name+path), Name: name, Scheme: scheme}
	j := Job{ID: shortID(f.ID + s.ID), Region: f, Source: s, Path: path, Status: "Complete", Updated: now()}
	m, e := inspect(j)
	if e != nil {
		return e
	}
	// r5 always recorded the user's explicit orientation. For new imports, do
	// not silently replace an existing contradictory declaration.
	check, err := openDB(path, true)
	if err != nil {
		return err
	}
	rows, err := check.query("SELECT value FROM metadata WHERE name='scheme'")
	check.close()
	if err != nil {
		return err
	}
	for _, r := range rows {
		if strings.TrimSpace(r[0]) != "" && strings.ToLower(strings.TrimSpace(r[0])) != scheme {
			return fmt.Errorf("selected row scheme disagrees with MBTiles metadata; choose the declared scheme")
		}
	}
	s.Format = m.Format
	j.Source = s
	j.Done = m.Tiles
	j.Lo = m.Min
	j.Hi = m.Max
	j.Estimate = float64(m.Tiles)
	j.Path = mapPath(a.state.Library, f, s)
	if _, e = os.Stat(j.Path); e == nil {
		return fmt.Errorf("destination exists")
	}
	if e = copyVerified(path, j.Path, m.SHA, m.Size); e != nil {
		return e
	}
	d, e := openDB(j.Path, false)
	if e != nil {
		_ = os.Remove(j.Path)
		return e
	}
	if e = d.exec("PRAGMA trusted_schema=OFF"); e == nil {
		e = d.tx(func() error {
			return d.exec("DELETE FROM metadata WHERE name='scheme'; INSERT INTO metadata(name,value) VALUES('scheme'," + q(scheme) + ")")
		})
	}
	d.close()
	if e != nil {
		_ = os.Remove(j.Path)
		return e
	}
	if sourceID != "" {
		provider, ok := a.source(sourceID)
		if !ok || !provider.Allowed {
			_ = os.Remove(j.Path)
			return fmt.Errorf("select an authorized download source")
		}
		for _, other := range a.state.Jobs {
			if other.Region.ID == f.ID && other.providerID() == provider.ID {
				_ = os.Remove(j.Path)
				return fmt.Errorf("another registered map already uses this region/source")
			}
		}
		if e = checkImportedFile(&j, provider); e != nil {
			_ = os.Remove(j.Path)
			return e
		}
		j.DownloadSourceID = provider.ID
	}
	j.Message = "Imported MBTiles; geographic completeness not verified"
	a.state.Jobs = append(a.state.Jobs, &j)
	return a.save()
}
func main() {
	var dir string
	var noBrowser bool
	var port int
	flag.StringVar(&dir, "data", "", "profile directory")
	flag.BoolVar(&noBrowser, "no-browser", false, "do not open browser")
	flag.IntVar(&port, "port", 0, "local port (0=automatic)")
	flag.Parse()
	if dir == "" {
		c, e := os.UserConfigDir()
		if e != nil {
			log.Fatal(e)
		}
		dir = filepath.Join(c, "XTAK", "VEIL Maps Downloader")
	}
	if e := os.MkdirAll(dir, 0755); e != nil {
		log.Fatal(e)
	}
	unlock, e := lockProfile(dir)
	if e != nil {
		log.Fatal(e)
	}
	defer unlock()
	a, e := newApp(dir)
	if e != nil {
		log.Fatal(e)
	}
	testDB, e := openDB(filepath.Join(dir, "startup-check.sqlite"), false)
	if e != nil {
		log.Fatal(e)
	}
	if e = testDB.exec("CREATE TABLE IF NOT EXISTS startup_check (v INTEGER); DELETE FROM startup_check; INSERT INTO startup_check VALUES(1);"); e != nil {
		testDB.close()
		log.Fatal(e)
	}
	testDB.close()
	_ = os.Remove(filepath.Join(dir, "startup-check.sqlite"))
	var token [32]byte
	if _, e = rand.Read(token[:]); e != nil {
		log.Fatal(e)
	}
	a.token = hex.EncodeToString(token[:])
	l, e := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if e != nil {
		log.Fatal(e)
	}
	u := "http://" + l.Addr().String() + "/#" + a.token
	fmt.Println("XTAK Offline Map Downloader v0.1.0-r11")
	fmt.Println(u)
	fmt.Println("Leave this window open while downloads run. Use Quit in the UI to exit.")
	srv := &http.Server{Handler: a.handler(l.Addr().String()), ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 1 << 20}
	go a.loop()
	go a.monitorLibrary()
	a.notify()
	go func() {
		if e := srv.Serve(l); e != nil && e != http.ErrServerClosed {
			log.Println(e)
		}
	}()
	if !noBrowser {
		if e = openBrowser(u); e != nil {
			fmt.Println("Open the URL above manually:", e)
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	select {
	case <-sig:
	case <-a.closed:
	}
	a.mu.Lock()
	a.stopping = true
	if a.cancel != nil {
		a.cancel()
	}
	if a.importCancel != nil && a.importProgress.CanCancel {
		a.importCancel()
	}
	if a.moveCancel != nil && a.moveProgress.CanCancel {
		a.moveCancel()
	}
	a.mu.Unlock()
	for i := 0; i < 100; i++ {
		a.mu.Lock()
		busy := a.active != "" || a.exporting || a.migrating || a.importing
		a.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	_ = io.Discard
}
