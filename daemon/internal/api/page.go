package api

import "net/http"

// handlePairPage sirve la página estática de vinculación. La extensión corre
// un content script en /pair* que lee el código del fragmento (#code=...), lo
// canjea por el token y marca <html data-aimeter-pair="ok">. Esta página solo
// refleja ese estado para el usuario; nunca embebe el token.
func (s *Server) handlePairPage(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'")
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_, _ = w.Write([]byte(pairPageHTML))
}

const pairPageHTML = `<!doctype html>
<html lang="es">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>AIMeter · Vincular navegador</title>
<style>
  :root { color-scheme: light dark; }
  * { box-sizing: border-box; }
  body {
    margin: 0; min-height: 100vh; display: grid; place-items: center;
    font: 15px/1.55 -apple-system, BlinkMacSystemFont, "SF Pro Text", "Helvetica Neue", sans-serif;
    background: Canvas; color: CanvasText; padding: 24px;
  }
  main { width: min(460px, 100%); }
  .card {
    border: 1px solid color-mix(in srgb, CanvasText 14%, transparent);
    border-radius: 16px; padding: 28px 26px;
    background: color-mix(in srgb, CanvasText 3%, Canvas);
  }
  .brand { display: flex; align-items: center; gap: 10px; margin-bottom: 18px; }
  .dot { width: 10px; height: 10px; border-radius: 50%; background: #0a84ff; box-shadow: 0 0 0 4px color-mix(in srgb, #0a84ff 22%, transparent); }
  .brand strong { font-size: 13px; letter-spacing: .08em; text-transform: uppercase; opacity: .72; }
  h1 { font-size: 22px; line-height: 1.25; margin: 0 0 10px; letter-spacing: -.01em; }
  p { margin: 0 0 10px; opacity: .82; }
  .status {
    margin: 18px 0 12px; padding: 12px 14px; border-radius: 10px; font-weight: 600;
    background: color-mix(in srgb, CanvasText 7%, transparent);
  }
  .status.ok { background: color-mix(in srgb, #30d158 22%, transparent); color: #1c8a3a; }
  .status.warn { background: color-mix(in srgb, #ff9f0a 22%, transparent); }
  .status.err { background: color-mix(in srgb, #ff453a 20%, transparent); }
  code {
    font: 12.5px/1.4 ui-monospace, "SF Mono", Menlo, monospace;
    background: color-mix(in srgb, CanvasText 9%, transparent);
    padding: 2px 6px; border-radius: 5px;
  }
  ol { margin: 10px 0 0; padding-left: 20px; }
  li { margin-bottom: 6px; }
  .foot { margin-top: 18px; font-size: 12px; opacity: .58; }
  @media (prefers-color-scheme: dark) { .status.ok { color: #6ee7a0; } }
</style>
</head>
<body>
<main>
  <div class="card">
    <div class="brand"><span class="dot"></span><strong>AIMeter</strong></div>
    <h1>Vincular el navegador con el daemon local</h1>
    <p>La extensión lee los límites reales de tus suscripciones (Claude, Codex y Gemini) desde las páginas que ya tenés abiertas y los envía al daemon en <code>127.0.0.1</code>.</p>
    <div id="status" class="status">Comprobando código de vinculación…</div>
    <p id="hint">El código es de un solo uso y vence a los 2 minutos.</p>
    <noscript><p class="status err">Necesitás JavaScript habilitado para completar la vinculación.</p></noscript>
  </div>
  <p class="foot">AIMeter nunca lee contraseñas ni credenciales: solo porcentajes y horarios de reset que la propia web muestra en tu sesión.</p>
</main>
<script>
(function () {
  var statusEl = document.getElementById('status');
  var hintEl = document.getElementById('hint');
  var root = document.documentElement;
  var code = '';
  try {
    var m = location.hash.match(/[#&]code=([A-Za-z0-9-]+)/);
    if (m) code = decodeURIComponent(m[1]);
  } catch (e) {}
  if (!code) {
    statusEl.textContent = 'Falta el código de vinculación. Volvé a pulsar “Conectar navegador” en AIMeter.';
    statusEl.className = 'status err';
    return;
  }
  statusEl.textContent = 'Esperando a la extensión de AIMeter…';
  var started = Date.now();
  var timer = setInterval(function () {
    var v = root.getAttribute('data-aimeter-pair');
    if (v === 'ok') {
      clearInterval(timer);
      statusEl.textContent = 'Extensión conectada ✓';
      statusEl.className = 'status ok';
      hintEl.textContent = 'Ya podés cerrar esta pestaña. Los límites de la web se van a sincronizar automáticamente.';
      try { history.replaceState(null, '', location.pathname); } catch (e) {}
    } else if (v && v.indexOf('error:') === 0) {
      clearInterval(timer);
      statusEl.textContent = 'No se pudo vincular: ' + v.slice(6);
      statusEl.className = 'status err';
    } else if (Date.now() - started > 2500) {
      statusEl.textContent = 'No detecté la extensión AIMeter en este navegador.';
      statusEl.className = 'status warn';
      hintEl.innerHTML = 'Instalá la extensión (chrome://extensions → Modo desarrollador → Cargar descomprimida → <code>extension/dist</code>) y volvé a pulsar <strong>Conectar navegador</strong> en AIMeter. El código vence a los 2 minutos.';
    }
  }, 200);
})();
</script>
</body>
</html>
`
