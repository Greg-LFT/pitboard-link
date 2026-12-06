package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// 1.7.0 : passerelle Moonraker : chemins, état, commandes longues (réponse « en cours »).
func TestProxy(t *testing.T) {
	var dernierScript string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/printer/objects/list":
			w.Write([]byte(`{"result":{"objects":["extruder","gcode_macro LOAD_FILAMENT","gcode_macro _INTERNE"]}}`))
		case "/server/files/list":
			w.Write([]byte(`{"result":[{"path":"cube.gcode","modified":1,"size":10}]}`))
		case "/server/files/gcodes/.thumbs/cube-300x300.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("\x89PNG\x00\x01binaire"))
		case "/printer/gcode/script":
			b := make([]byte, 512)
			n, _ := r.Body.Read(b)
			dernierScript = string(b[:n])
			if strings.Contains(dernierScript, "G28") {
				time.Sleep(7 * time.Second) // commande longue
			}
			w.Write([]byte(`{"result":"ok"}`))
		case "/printer/print/start":
			w.Write([]byte(`{"result":"ok"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	dir, _ := os.MkdirTemp("", "kl")
	defer os.RemoveAll(dir)
	st, _ := openStore(dir)
	cfg := st.Config()
	cfg.Moonraker = srv.URL
	st.SaveConfig(cfg)
	k := newKlipper(st, 0, make(chan struct{}, 1))
	k.s.Phase = PhIdle

	if c, m, b := k.Proxy("GET", "/server/files/list?root=gcodes", nil); c != 200 || m != "application/json" || !strings.Contains(string(b), "cube") {
		t.Fatalf("liste : %d %s %s", c, m, b)
	}
	if c, m, b := k.Proxy("GET", "/server/files/gcodes/.thumbs/cube-300x300.png", nil); c != 200 || m != "image/png" || len(b) != 13 {
		t.Fatalf("miniature : %d %s %d", c, m, len(b))
	}
	if c, _, _ := k.Proxy("GET", "/server/files/gcodes/cube.gcode", nil); c != 403 {
		t.Fatalf("téléchargement d'un G-code : %d au lieu de 403", c)
	}
	if c, _, _ := k.Proxy("GET", "/server/files/gcodes/../../etc/passwd.png", nil); c != 400 {
		t.Fatalf("chemin avec .. : %d", c)
	}
	if c, _, _ := k.Proxy("POST", "/machine/reboot", nil); c != 403 {
		t.Fatalf("redémarrage machine : %d", c)
	}
	if c, _, b := k.Proxy("POST", "/printer/gcode/script", []byte(`{"script":"LOAD_FILAMENT"}`)); c != 200 {
		t.Fatalf("macro : %d %s", c, b)
	}
	if c, _, _ := k.Proxy("POST", "/printer/gcode/script", []byte(`{"script":"_INTERNE2"}`)); c != 403 {
		t.Fatalf("macro inconnue : %d", c)
	}
	// Commande longue : « en cours » au bout de 6 s, puis refus d'une seconde commande tant qu'elle tourne.
	if c, _, b := k.Proxy("POST", "/printer/gcode/script", []byte(`{"script":"G28"}`)); c != 202 {
		t.Fatalf("G28 : %d %s", c, b)
	}
	if c, _, _ := k.Proxy("POST", "/printer/gcode/script", []byte(`{"script":"M104 S0"}`)); c != 409 {
		t.Fatalf("pendant G28 : %d", c)
	}
	time.Sleep(1500 * time.Millisecond)
	if c, _, _ := k.Proxy("POST", "/printer/gcode/script", []byte(`{"script":"M104 S0"}`)); c != 200 {
		t.Fatalf("après G28 : %d", c)
	}
	// En impression : lancement et mouvements refusés, réglages permis.
	k.s.Phase = PhPrinting
	if c, _, _ := k.Proxy("POST", "/printer/print/start?filename=cube.gcode", nil); c != 409 {
		t.Fatalf("lancement pendant une impression : %d", c)
	}
	if c, _, _ := k.Proxy("POST", "/printer/gcode/script", []byte(`{"script":"G91\nG1 Z5"}`)); c != 403 {
		t.Fatalf("mouvement pendant une impression : %d", c)
	}
	if c, _, _ := k.Proxy("POST", "/printer/gcode/script", []byte(`{"script":"M220 S120"}`)); c != 200 {
		t.Fatalf("vitesse pendant une impression : %d", c)
	}
	k.s.Phase = PhIdle
	if c, _, _ := k.Proxy("POST", "/printer/print/start?filename=cube.gcode", nil); c != 200 {
		t.Fatalf("lancement au repos : %d", c)
	}
}

func TestProxyFilament(t *testing.T) {
	k := &Klipper{}
	if c, _, _ := k.Proxy("GET", "/server/database/item?namespace=moonraker", nil); c != 403 {
		t.Fatalf("autre namespace accepté : %d", c)
	}
	if c, _, _ := k.Proxy("GET", "/server/database/item?namespace=lane_data&namespace=moonraker", nil); c != 403 {
		t.Fatalf("double namespace accepté : %d", c)
	}
	if c, _, _ := k.Proxy("POST", "/server/spoolman/proxy", []byte(`{"request_method":"DELETE","path":"/v1/spool/1"}`)); c != 403 {
		t.Fatalf("écriture Spoolman acceptée : %d", c)
	}
	if c, _, _ := k.Proxy("POST", "/server/spoolman/proxy", []byte(`{"request_method":"GET","path":"/v1/../x"}`)); c != 403 && c != 400 {
		t.Fatalf("chemin Spoolman douteux accepté : %d", c)
	}
}
