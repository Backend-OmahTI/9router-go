// Package portal serves the teammate self-service page: a single static HTML
// document that lets a member paste their own engine API key and see the
// remaining budget and the requests they have made with it.
//
// The page holds no server state and performs no privileged reads of its own:
// every number it shows comes from GET /v1/me/status and GET /v1/me/sessions,
// authenticated with the key the member pastes. A key can therefore only ever
// see its own spend — the same guarantee the self-service endpoints already
// make. Serving this page anonymously is safe for the same reason: it is a
// form, not a data source, and an unauthenticated visitor sees an empty page
// until they present a valid key.
package portal

import (
	"net/http"
)

// Handler returns the self-service portal page.
func Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// No third-party origins, no inline secrets: the page is self-contained.
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte(pageHTML))
	}
}

const pageHTML = `<!doctype html>
<html lang="id">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<meta name="robots" content="noindex,nofollow" />
<title>Portal Anggota — Cek Sisa Saldo &amp; Request</title>
<style>
  :root{
    --bg:#0f1115; --surface:#171a21; --surface2:#1e222b; --border:#2a2f3a;
    --text:#e7e9ee; --muted:#9aa3b2; --brand:#e56a4a; --ok:#3fb950; --warn:#d29922; --bad:#f85149;
  }
  *{box-sizing:border-box}
  body{margin:0;background:var(--bg);color:var(--text);
    font-family:system-ui,-apple-system,"Segoe UI",Roboto,Helvetica,Arial,sans-serif;
    line-height:1.5;-webkit-font-smoothing:antialiased}
  .wrap{max-width:880px;margin:0 auto;padding:24px 16px 64px}
  header{display:flex;align-items:center;gap:12px;margin-bottom:20px}
  .dot{width:12px;height:12px;border-radius:50%;background:var(--brand)}
  h1{font-size:20px;margin:0;font-weight:650}
  .sub{color:var(--muted);font-size:13px;margin:2px 0 0}
  .card{background:var(--surface);border:1px solid var(--border);border-radius:14px;padding:18px;margin-bottom:16px}
  label{display:block;font-size:13px;color:var(--muted);margin-bottom:6px}
  .row{display:flex;gap:10px;flex-wrap:wrap}
  input[type=password],input[type=text]{flex:1;min-width:220px;background:var(--surface2);
    border:1px solid var(--border);border-radius:10px;color:var(--text);padding:11px 12px;font-size:14px;font-family:ui-monospace,Menlo,Consolas,monospace}
  input:focus{outline:none;border-color:var(--brand)}
  button{background:var(--brand);color:#fff;border:0;border-radius:10px;padding:11px 18px;
    font-size:14px;font-weight:600;cursor:pointer}
  button:hover{filter:brightness(1.06)}
  button.ghost{background:transparent;border:1px solid var(--border);color:var(--text);font-weight:500}
  .muted{color:var(--muted)}
  .grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:12px}
  .stat{background:var(--surface2);border:1px solid var(--border);border-radius:12px;padding:14px}
  .stat .k{font-size:12px;color:var(--muted);margin-bottom:4px}
  .stat .v{font-size:20px;font-weight:650}
  .bar{height:10px;border-radius:6px;background:var(--surface2);overflow:hidden;margin-top:8px}
  .bar>span{display:block;height:100%;width:0;background:var(--ok);transition:width .3s}
  table{width:100%;border-collapse:collapse;font-size:13px}
  th,td{text-align:left;padding:8px 10px;border-bottom:1px solid var(--border);white-space:nowrap}
  th{color:var(--muted);font-weight:600;font-size:12px;text-transform:uppercase;letter-spacing:.03em}
  td.num,th.num{text-align:right;font-variant-numeric:tabular-nums}
  .scroll{overflow-x:auto}
  .pill{display:inline-block;font-size:12px;padding:2px 9px;border-radius:999px;border:1px solid var(--border);color:var(--muted)}
  .pill.ok{color:var(--ok);border-color:#1f3a26}.pill.bad{color:var(--bad);border-color:#3a2020}
  .err{color:var(--bad);font-size:14px;margin-top:10px;white-space:pre-wrap}
  .hide{display:none}
  .models span{display:inline-block;background:var(--surface2);border:1px solid var(--border);
    border-radius:8px;padding:3px 8px;margin:3px 4px 0 0;font-size:12px;font-family:ui-monospace,Menlo,Consolas,monospace}
  h2{font-size:15px;margin:0 0 12px;font-weight:600}
  .foot{color:var(--muted);font-size:12px;margin-top:18px}
  a{color:var(--brand)}
</style>
</head>
<body>
<div class="wrap">
  <header>
    <span class="dot"></span>
    <div>
      <h1>Portal Anggota</h1>
      <p class="sub">Paste API key kamu untuk melihat sisa saldo &amp; request yang sudah dipakai.</p>
    </div>
  </header>

  <div class="card">
    <label for="key">API key kamu</label>
    <div class="row">
      <input id="key" type="password" placeholder="sk-..." autocomplete="off" spellcheck="false" />
      <button id="go" onclick="load()">Lihat</button>
      <button class="ghost" onclick="forget()">Hapus</button>
    </div>
    <div id="err" class="err hide"></div>
    <p class="sub" style="margin-top:10px">Key hanya disimpan di tab ini (sessionStorage) dan hanya dikirim ke server ini. Jangan pakai di komputer bersama.</p>
  </div>

  <div id="out" class="hide">
    <div class="card">
      <h2>Ringkasan <span id="statusPill" class="pill" style="margin-left:8px"></span></h2>
      <div class="grid" id="stats"></div>
      <div id="budgetWrap" style="margin-top:14px">
        <div class="muted" id="budgetLabel" style="font-size:13px"></div>
        <div class="bar"><span id="budgetBar"></span></div>
        <div class="muted" id="budgetNote" style="font-size:12px;margin-top:6px"></div>
      </div>
    </div>

    <div class="card">
      <h2>Pemakaian per periode</h2>
      <div class="scroll"><table id="usageTbl">
        <thead><tr><th>Periode</th><th class="num">Request</th><th class="num">Token</th><th class="num">Biaya (USD)</th></tr></thead>
        <tbody></tbody>
      </table></div>
    </div>

    <div class="card">
      <h2>Request terakhir (per model)</h2>
      <div class="scroll"><table id="sessTbl">
        <thead><tr><th>Provider</th><th>Model</th><th class="num">Req</th><th class="num">Token</th><th class="num">Biaya</th><th>Terakhir</th></tr></thead>
        <tbody></tbody>
      </table></div>
      <p class="muted" id="sessEmpty" style="margin:10px 0 0;font-size:13px" class="hide"></p>
    </div>

    <div class="card" id="modelsCard">
      <h2>Model yang diizinkan</h2>
      <div class="models" id="models"></div>
    </div>
  </div>

  <p class="foot">Butuh key? Hubungi admin divisi. Halaman ini hanya menampilkan data milik key yang kamu masukkan.</p>
</div>

<script>
(function(){
  var KEYSTORE = "portal_key";
  var $ = function(id){ return document.getElementById(id); };

  function fmtUSD(n){
    if (n === null || n === undefined || isNaN(n)) return "-";
    var v = Number(n);
    if (v === 0) return "$0";
    if (v < 0.01) return "$" + v.toFixed(6);
    return "$" + v.toFixed(4);
  }
  function fmtInt(n){
    if (n === null || n === undefined) return "-";
    return Number(n).toLocaleString("id-ID");
  }
  function showErr(msg){ var e=$("err"); e.textContent=msg; e.classList.remove("hide"); }
  function clearErr(){ $("err").classList.add("hide"); $("err").textContent=""; }

  function authHeaders(key){ return { "Authorization": "Bearer " + key, "Accept": "application/json" }; }

  async function load(){
    clearErr();
    var key = $("key").value.trim();
    if (!key){ showErr("Masukkan API key dulu."); return; }
    try { sessionStorage.setItem(KEYSTORE, key); } catch(e){}
    $("go").disabled = true; $("go").textContent = "Memuat...";
    try {
      var base = window.location.origin;
      var r1 = await fetch(base + "/v1/me/status", { headers: authHeaders(key) });
      if (r1.status === 401 || r1.status === 403){
        showErr("API key tidak valid atau tidak aktif."); return;
      }
      if (!r1.ok){ showErr("Gagal memuat status (HTTP " + r1.status + ")."); return; }
      var st = await r1.json();

      var sessions = [];
      var r2 = await fetch(base + "/v1/me/sessions?limit=100&sort=lastSeen&order=desc", { headers: authHeaders(key) });
      if (r2.ok){ try { var sj = await r2.json(); sessions = sj.sessions || []; } catch(e){} }

      render(st, sessions);
    } catch(e){
      showErr("Tidak bisa menghubungi server: " + (e && e.message ? e.message : e));
    } finally {
      $("go").disabled = false; $("go").textContent = "Lihat";
    }
  }

  function budgetSpent(st){
    // Mirror the budget engine's window: total->lifetime, monthly->thisMonth,
    // weekly->thisWeek, daily->today. The me/status windows are UTC, as is the
    // engine's, so the numbers agree.
    var u = st.usage || {};
    var per = (st.limits && st.limits.budgetPeriod) || "";
    var win = per === "daily" ? "today" : per === "weekly" ? "thisWeek" : per === "monthly" ? "thisMonth" : "lifetime";
    var w = u[win] || {};
    return { cost: Number(w.costUsd || 0), window: win, period: per || "total" };
  }

  function render(st, sessions){
    $("out").classList.remove("hide");
    var lim = st.limits || {};
    var b = budgetSpent(st);

    var pill = $("statusPill");
    var active = st.key && st.key.isActive === 1;
    pill.textContent = active ? "aktif" : "nonaktif";
    pill.className = "pill " + (active ? "ok" : "bad");

    // stat cards
    var limitUSD = (lim.limitMicros || 0) / 1e6;
    var hasBudget = (lim.limitMicros || 0) > 0;
    var remaining = hasBudget ? Math.max(0, limitUSD - b.cost) : null;

    var cards = [];
    cards.push(stat("Nama key", (st.key && st.key.name) ? st.key.name : "-"));
    if (hasBudget){
      cards.push(stat("Jatah", fmtUSD(limitUSD)));
      cards.push(stat("Terpakai", fmtUSD(b.cost)));
      cards.push(stat("Sisa", fmtUSD(remaining)));
    } else {
      cards.push(stat("Jatah", "tanpa batas"));
      cards.push(stat("Terpakai (" + b.window + ")", fmtUSD(b.cost)));
    }
    cards.push(stat("Total request", fmtInt((st.usage && st.usage.lifetime || {}).requests)));
    $("stats").innerHTML = cards.join("");

    // budget bar
    if (hasBudget){
      $("budgetWrap").style.display = "";
      var pct = limitUSD > 0 ? Math.min(100, (b.cost / limitUSD) * 100) : 0;
      var bar = $("budgetBar");
      bar.style.width = pct.toFixed(1) + "%";
      bar.style.background = pct >= 100 ? "var(--bad)" : pct >= (lim.alertPct || 80) ? "var(--warn)" : "var(--ok)";
      $("budgetLabel").textContent = "Pemakaian jatah (" + b.period + "): " + pct.toFixed(1) + "%";
      var note = "";
      if (lim.hardCutoff && pct >= 100) note = "Jatah habis — request akan ditolak sampai di-reset admin.";
      else if (lim.hardCutoff) note = "Hard cutoff aktif: begitu jatah habis, request otomatis ditolak.";
      else note = "Tanpa hard cutoff: pemakaian tetap tercatat walau lewat jatah.";
      $("budgetNote").textContent = note;
    } else {
      $("budgetWrap").style.display = "none";
    }

    // usage table
    var u = st.usage || {};
    var order = [["today","Hari ini"],["thisWeek","Minggu ini"],["thisMonth","Bulan ini"],["lifetime","Total"]];
    var rows = order.map(function(p){
      var w = u[p[0]] || {};
      return "<tr><td>" + p[1] + "</td><td class='num'>" + fmtInt(w.requests) +
        "</td><td class='num'>" + fmtInt(w.totalTokens) + "</td><td class='num'>" + fmtUSD(w.costUsd) + "</td></tr>";
    });
    $("usageTbl").querySelector("tbody").innerHTML = rows.join("");

    // sessions table
    var tb = $("sessTbl").querySelector("tbody");
    if (!sessions.length){
      tb.innerHTML = "";
      $("sessTbl").style.display = "none";
      var em = $("sessEmpty"); em.textContent = "Belum ada request tercatat."; em.classList.remove("hide");
    } else {
      $("sessTbl").style.display = "";
      $("sessEmpty").classList.add("hide");
      tb.innerHTML = sessions.map(function(s){
        return "<tr><td>" + esc(s.provider) + "</td><td>" + esc(s.model) + "</td><td class='num'>" +
          fmtInt(s.requests) + "</td><td class='num'>" + fmtInt(s.tokens) + "</td><td class='num'>" +
          fmtUSD(s.costUsd) + "</td><td>" + esc(shortTime(s.lastSeen)) + "</td></tr>";
      }).join("");
    }

    // allowed models
    var am = st.allowedModels || [];
    var mc = $("modelsCard");
    if (!am.length){ mc.style.display = "none"; }
    else {
      mc.style.display = "";
      $("models").innerHTML = am.map(function(m){ return "<span>" + esc(m) + "</span>"; }).join("");
    }
  }

  function stat(k, v){
    return "<div class='stat'><div class='k'>" + esc(k) + "</div><div class='v'>" + esc(String(v)) + "</div></div>";
  }
  function esc(s){
    s = (s === null || s === undefined) ? "" : String(s);
    return s.replace(/[&<>"']/g, function(c){
      return {"&":"&amp;","<":"&lt;",">":"&gt;","\"":"&quot;","'":"&#39;"}[c];
    });
  }
  function shortTime(t){
    if (!t) return "-";
    var d = new Date(t);
    if (isNaN(d.getTime())) return t;
    return d.toLocaleString("id-ID", { day:"2-digit", month:"short", hour:"2-digit", minute:"2-digit" });
  }

  function forget(){
    try { sessionStorage.removeItem(KEYSTORE); } catch(e){}
    $("key").value = "";
    $("out").classList.add("hide");
    clearErr();
  }

  // Restore the key from this tab (sessionStorage), then auto-load.
  try {
    var saved = sessionStorage.getItem(KEYSTORE);
    if (saved){ $("key").value = saved; load(); }
  } catch(e){}

  $("key").addEventListener("keydown", function(e){ if (e.key === "Enter") load(); });

  // The two buttons call load()/forget() from inline onclick handlers, which
  // resolve against the global scope. Expose them explicitly so the page works
  // whether or not the browser treats inline handlers as global lookups.
  window.load = load;
  window.forget = forget;
})();
</script>
</body>
</html>
`
