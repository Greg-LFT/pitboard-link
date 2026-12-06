package main

// 1.7.0 : passerelle Moonraker pour la page imprimante de l'app : fichiers et lancement à distance,
// températures, vitesses, extrusion, mise à l'origine, bed mesh, macros. Liste blanche de chemins et de
// commandes, état de l'imprimante vérifié ici (mouvements et lancement seulement au repos).
// Mêmes règles que le PitBoard P4 (firmware 0.12.0).

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var klSur = map[string]bool{
	"SET_HEATER_TEMPERATURE": true, "M104": true, "M140": true, "M141": true, "M106": true, "M107": true,
	"SET_FAN_SPEED": true, "M220": true, "M221": true, "SET_GCODE_OFFSET": true, "M117": true, "SET_LED": true,
	"PAUSE": true, "RESUME": true, "M600": true, "SET_PRINT_STATS_INFO": true, "SET_FILAMENT_SENSOR": true,
}

var klRepos = map[string]bool{
	"G28": true, "G0": true, "G1": true, "G90": true, "G91": true, "G92": true, "M82": true, "M83": true,
	"M84": true, "M18": true, "M109": true, "M190": true, "BED_MESH_CALIBRATE": true, "BED_MESH_PROFILE": true,
	"BED_MESH_CLEAR": true, "SAVE_CONFIG": true, "FIRMWARE_RESTART": true, "RESTART": true,
	"TURN_OFF_HEATERS": true, "QUAD_GANTRY_LEVEL": true, "Z_TILT_ADJUST": true, "SCREWS_TILT_CALCULATE": true,
}

var klIdent = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,62}$`)

// Commandes longues (mise à l'origine, bed mesh, chauffe attendue) : jusqu'à 7 min.
var klScriptClient = &http.Client{Timeout: 7 * time.Minute}

type klScriptEtat struct {
	mu      sync.Mutex
	enCours bool
}

var klScripts sync.Map // emplacement → *klScriptEtat

type klMacrosCache struct {
	mu  sync.Mutex
	at  time.Time
	set map[string]bool
}

var klMacros sync.Map // emplacement → *klMacrosCache

func (k *Klipper) macroConnue(nom string) bool {
	v, _ := klMacros.LoadOrStore(k.slot, &klMacrosCache{})
	c := v.(*klMacrosCache)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.set == nil || time.Since(c.at) > time.Minute {
		if code, b := k.get("/printer/objects/list"); code == 200 {
			var r struct {
				Result struct {
					Objects []string `json:"objects"`
				} `json:"result"`
			}
			if json.Unmarshal(b, &r) == nil {
				set := map[string]bool{}
				for _, o := range r.Result.Objects {
					if strings.HasPrefix(o, "gcode_macro ") {
						set[strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(o, "gcode_macro ")))] = true
					}
				}
				c.set, c.at = set, time.Now()
			}
		}
	}
	return c.set[nom]
}

// scriptRefus : raison du refus d'un script G-code, ou "" s'il est autorisé.
func (k *Klipper) scriptRefus(script string, enImpression bool) string {
	if script == "" || len(script) > 2000 {
		return "script vide ou trop long"
	}
	n := 0
	for _, l := range strings.Split(script, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, ";") {
			continue
		}
		if n++; n > 20 {
			return "trop de lignes"
		}
		t := strings.ToUpper(strings.Fields(l)[0])
		switch {
		case klSur[t]:
		case klRepos[t]:
			if enImpression {
				return "« " + t + " » : seulement quand l'imprimante est au repos"
			}
		case klIdent.MatchString(t) && k.macroConnue(t):
		default:
			return "commande non autorisée : " + t
		}
	}
	return ""
}

func klMime(path string) string {
	p := strings.ToLower(path)
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	switch {
	case strings.HasSuffix(p, ".png"):
		return "image/png"
	case strings.HasSuffix(p, ".jpg"), strings.HasSuffix(p, ".jpeg"):
		return "image/jpeg"
	}
	return "application/json"
}

func klErr(code int, msg string) (int, string, []byte) {
	b, _ := json.Marshal(map[string]string{"error": msg})
	return code, "application/json", b
}

// Proxy : requête de l'app vers Moonraker (chemin Moonraker dans ?path=).
func (k *Klipper) Proxy(method, mpath string, body []byte) (int, string, []byte) {
	k.mu.Lock()
	ph := k.s.Phase
	k.mu.Unlock()
	enImpression := ph == PhPrinting || ph == PhPaused
	if !strings.HasPrefix(mpath, "/") || strings.Contains(mpath, "..") || strings.ContainsAny(mpath, " \r\n") {
		return klErr(400, "chemin invalide")
	}
	chemin := mpath
	if i := strings.IndexByte(chemin, '?'); i >= 0 {
		chemin = chemin[:i]
	}
	switch {
	case method == "GET":
		ok := chemin == "/server/files/list" || chemin == "/server/files/metadata" || chemin == "/server/history/list" ||
			chemin == "/printer/objects/list" || chemin == "/printer/objects/query" || chemin == "/printer/gcode/help" ||
			chemin == "/server/files/roots" ||
			(strings.HasPrefix(chemin, "/server/files/gcodes/") && strings.HasPrefix(klMime(chemin), "image/")) ||
			// 1.7.1 : filament. Spoolman (bobine active) et emplacements « lane_data » (AFC, Happy Hare, Orca).
			chemin == "/server/spoolman/status" || chemin == "/server/spoolman/spool_id" ||
			(chemin == "/server/database/item" && strings.Contains(mpath, "namespace=lane_data") && strings.Count(mpath, "namespace=") == 1)
		if !ok {
			return klErr(403, "lecture non autorisée")
		}
		code, b := k.do("GET", mpath, nil)
		if code <= 0 {
			return klErr(502, "Moonraker ne répond pas")
		}
		return code, klMime(mpath), b
	case method == "POST" && (chemin == "/server/spoolman/spool_id" || chemin == "/server/spoolman/proxy"):
		if chemin == "/server/spoolman/proxy" {
			// Lecture seule de Spoolman (liste des bobines) : méthode GET et chemin /v1/… uniquement.
			var req struct {
				Methode string `json:"request_method"`
				Chemin  string `json:"path"`
			}
			if json.Unmarshal(body, &req) != nil {
				return klErr(400, "requête invalide")
			}
			if strings.ToUpper(req.Methode) != "GET" || !strings.HasPrefix(req.Chemin, "/v1/") || strings.Contains(req.Chemin, "..") {
				return klErr(403, "Spoolman : lecture seule")
			}
		}
		if body == nil {
			body = []byte("{}")
		}
		code, b := k.do("POST", mpath, body)
		if code <= 0 {
			return klErr(502, "Moonraker ne répond pas")
		}
		return code, "application/json", b
	case method == "POST" && chemin == "/printer/print/start":
		if enImpression || ph == PhOffline || ph == PhUnknown {
			if enImpression {
				return klErr(409, "une impression est déjà en cours")
			}
			return klErr(409, "imprimante injoignable")
		}
		if body == nil {
			body = []byte("{}")
		}
		code, b := k.do("POST", mpath, body)
		if code <= 0 {
			return klErr(502, "Moonraker ne répond pas")
		}
		return code, "application/json", b
	case method == "POST" && chemin == "/printer/gcode/script":
		var req struct {
			Script string `json:"script"`
		}
		_ = json.Unmarshal(body, &req)
		if r := k.scriptRefus(req.Script, enImpression); r != "" {
			return klErr(403, r)
		}
		v, _ := klScripts.LoadOrStore(k.slot, &klScriptEtat{})
		e := v.(*klScriptEtat)
		e.mu.Lock()
		if e.enCours {
			e.mu.Unlock()
			return klErr(409, "une commande précédente est encore en cours")
		}
		e.enCours = true
		e.mu.Unlock()
		type res struct {
			code int
			b    []byte
		}
		fini := make(chan res, 1)
		go func() {
			defer func() { e.mu.Lock(); e.enCours = false; e.mu.Unlock() }()
			js, _ := json.Marshal(map[string]string{"script": req.Script})
			hr, err := http.NewRequest("POST", k.base()+"/printer/gcode/script", bytes.NewReader(js))
			if err != nil {
				fini <- res{-1, nil}
				return
			}
			hr.Header.Set("Content-Type", "application/json")
			if key := k.pc().APIKey; key != "" {
				hr.Header.Set("X-Api-Key", key)
			}
			resp, err := klScriptClient.Do(hr)
			if err != nil {
				fini <- res{-1, nil}
				return
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			fini <- res{resp.StatusCode, b}
		}()
		// Réponse tout de suite si la commande finit en 6 s ; sinon « en cours » (l'app suit l'état).
		select {
		case r := <-fini:
			if r.code <= 0 {
				return klErr(502, "Moonraker ne répond pas")
			}
			return r.code, "application/json", r.b
		case <-time.After(6 * time.Second):
			return 202, "application/json", []byte(`{"result":"en cours"}`)
		}
	}
	return klErr(403, "action non autorisée "+strconv.Quote(method))
}
