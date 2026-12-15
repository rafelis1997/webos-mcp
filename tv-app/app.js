(function () {
  var API = "http://127.0.0.1:8766";
  var state = null;
  var revealToken = false;
  var focusIndex = 0;
  var lastQRText = "";
  var qrMode = "remote"; // "remote" (auto-login phone setup) | "mcp"

  var el = {
    pill: document.getElementById("status-pill"),
    tsPill: document.getElementById("ts-pill"),
    uptime: document.getElementById("uptime"),
    lanUrl: document.getElementById("lan-url"),
    qrTitle: document.getElementById("qr-title"),
    qrImg: document.getElementById("qr-img"),
    qrHint: document.getElementById("qr-hint"),
    qrUrl: document.getElementById("qr-url"),
    token: document.getElementById("static-token"),
    pinCode: document.getElementById("pin-code"),
    pinExpiry: document.getElementById("pin-expiry"),
    pairedList: document.getElementById("paired-list"),
    auditList: document.getElementById("audit-list"),
    logCount: document.getElementById("log-count"),
    daemonErr: document.getElementById("daemon-err"),
    btnInstallSvc: document.getElementById("btn-install-svc"),
    btnQrMode: document.getElementById("btn-qr-mode"),
    btnTsRetry: document.getElementById("btn-ts-retry"),
    btnTsLogout: document.getElementById("btn-ts-logout"),
    btnReveal: document.getElementById("btn-reveal"),
    btnRotate: document.getElementById("btn-rotate"),
    btnPin: document.getElementById("btn-pin"),
    btnPause: document.getElementById("btn-pause"),
    btnToastToggle: document.getElementById("btn-toast-toggle"),
    btnPowerToggle: document.getElementById("btn-power-toggle"),
    btnTestToast: document.getElementById("btn-test-toast")
  };

  function req(method, path, body, cb) {
    var xhr = new XMLHttpRequest();
    xhr.open(method, API + path, true);
    xhr.timeout = 4000;
    if (body) {
      xhr.setRequestHeader("Content-Type", "application/json");
    }
    xhr.onreadystatechange = function () {
      if (xhr.readyState !== 4) return;
      if (xhr.status >= 200 && xhr.status < 300) {
        try {
          cb(null, JSON.parse(xhr.responseText));
        } catch (e) {
          cb(e);
        }
      } else {
        cb(new Error("HTTP " + xhr.status));
      }
    };
    xhr.onerror = function () { cb(new Error("Daemon unreachable")); };
    xhr.ontimeout = function () { cb(new Error("Daemon timeout")); };
    xhr.send(body ? JSON.stringify(body) : null);
  }

  function formatUptime(sec) {
    if (!sec || sec < 0) return "";
    var h = Math.floor(sec / 3600);
    var m = Math.floor((sec % 3600) / 60);
    var s = sec % 60;
    if (h > 0) return "Up " + h + "h " + m + "m";
    if (m > 0) return "Up " + m + "m " + s + "s";
    return "Up " + s + "s";
  }

  function maskToken(t) {
    if (!t) return "—";
    if (revealToken || t.length < 14) return t;
    return t.slice(0, 8) + "••••••••••••" + t.slice(-6);
  }

  function escapeHtml(str) {
    return String(str || "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;");
  }

  function setQR(text) {
    if (!text || text === lastQRText) return;
    lastQRText = text;
    el.qrImg.src = API + "/api/qr?text=" + encodeURIComponent(text);
  }

  function renderTailscaleAndQR() {
    var ts = state.tailscale || {};
    var lanMcp = state.lan_mcp_url || "";
    var lanBase = lanMcp.replace(/\/mcp$/, "");
    var pubBase = state.public_url ? state.public_url.replace(/\/$/, "") : "";
    var pubMcp = pubBase ? pubBase + "/mcp" : "";
    var remoteBase = pubBase || lanBase;
    var remoteAutoUrl = remoteBase && state.static_token ? (remoteBase + "/remote#token=" + encodeURIComponent(state.static_token)) : "";

    el.btnInstallSvc.style.display = "none";
    el.btnTsRetry.style.display = "none";
    el.btnQrMode.textContent = qrMode === "remote" ? "Switch QR: MCP Link" : "Switch QR: /remote Setup";

    if (qrMode === "remote" && remoteAutoUrl) {
      el.qrTitle.textContent = "Scan to Configure AI Keys & Control TV";
      el.qrHint.textContent = "Opens /remote logged in automatically (Google · Claude · GPT · Tailscale)";
      el.qrUrl.textContent = remoteBase + "/remote";
      setQR(remoteAutoUrl);
      if (ts.enabled && ts.state === "running_funnel") {
        el.tsPill.textContent = "FUNNEL ACTIVE";
        el.tsPill.className = "pill pill-active";
      } else if (ts.enabled && ts.state === "needs_login") {
        el.tsPill.textContent = "TAILSCALE: LOGIN";
        el.tsPill.className = "pill pill-paused";
      } else {
        el.tsPill.textContent = ts.enabled ? (ts.state || "TAILSCALE").toUpperCase() : "LAN ONLY";
        el.tsPill.className = "pill pill-paused";
      }
      return;
    }

    if (ts.enabled && ts.state === "needs_login" && ts.auth_url) {
      el.tsPill.textContent = "TAILSCALE: LOGIN";
      el.tsPill.className = "pill pill-paused";
      el.qrTitle.textContent = "Scan to Connect TV to Tailscale";
      el.qrHint.textContent = "Point your phone camera here & tap Connect";
      el.qrUrl.textContent = ts.auth_url;
      setQR(ts.auth_url);
      return;
    }

    if (ts.enabled && ts.state === "running_funnel" && pubMcp) {
      el.tsPill.textContent = "FUNNEL ACTIVE";
      el.tsPill.className = "pill pill-active";
      el.qrTitle.textContent = "Public MCP Connection Link (HTTPS)";
      el.qrHint.textContent = "Scan or paste into ChatGPT / Claude (OAuth)";
      el.qrUrl.textContent = pubMcp;
      setQR(pubMcp);
      return;
    }

    if (ts.enabled && ts.state === "running_tailnet_only") {
      el.tsPill.textContent = "TAILNET ONLY";
      el.tsPill.className = "pill pill-paused";
      el.qrTitle.textContent = "Enable Tailscale Funnel";
      el.qrHint.textContent = "Enable HTTPS & Funnel in Tailscale Admin, then tap Retry Funnel";
      el.qrUrl.textContent = pubMcp || "https://login.tailscale.com/admin/dns";
      el.btnTsRetry.style.display = "inline-block";
      setQR("https://login.tailscale.com/admin/dns");
      return;
    }

    if (ts.enabled && ts.state === "error") {
      el.tsPill.textContent = "TAILSCALE ERR";
      el.tsPill.className = "pill pill-offline";
      el.qrTitle.textContent = "LAN MCP Connection Link";
      el.qrHint.textContent = "Tailscale error: " + (ts.error || "unknown");
      el.qrUrl.textContent = lanMcp;
      el.btnTsRetry.style.display = "inline-block";
      setQR(lanMcp);
      return;
    }

    el.tsPill.textContent = ts.enabled ? "TAILSCALE..." : "LAN ONLY";
    el.tsPill.className = "pill pill-paused";
    el.qrTitle.textContent = "LAN MCP Connection Link";
    el.qrHint.textContent = ts.enabled ? "Connecting to Tailscale..." : "Local network MCP endpoint";
    el.qrUrl.textContent = lanMcp;
    setQR(lanMcp);
  }

  function render() {
    if (!state) return;

    el.daemonErr.textContent = "";
    el.uptime.textContent = formatUptime(state.uptime_seconds);
    el.lanUrl.textContent = "LAN: " + (state.lan_mcp_url || "—");

    renderTailscaleAndQR();

    el.token.textContent = maskToken(state.static_token);
    el.btnReveal.textContent = revealToken ? "Hide Token" : "Show Token";

    if (state.paused) {
      el.pill.textContent = "PAUSED";
      el.pill.className = "pill pill-paused";
      el.btnPause.textContent = "Resume MCP Server";
      el.btnPause.className = "btn btn-success";
    } else {
      el.pill.textContent = "MCP ACTIVE";
      el.pill.className = "pill pill-active";
      el.btnPause.textContent = "Pause MCP Server";
      el.btnPause.className = "btn btn-danger";
    }

    el.btnToastToggle.textContent = "Toast on Action: " + (state.toast_on_action ? "ON" : "OFF");
    el.btnPowerToggle.textContent = "Allow Power Off: " + (state.allow_power_off ? "ON" : "OFF");

    if (state.pairing_pin && state.pairing_pin.code) {
      el.pinCode.textContent = state.pairing_pin.code;
      var rem = state.pairing_pin.expires_in || 0;
      el.pinExpiry.textContent = "Expires in " + Math.floor(rem / 60) + "m " + (rem % 60) + "s";
    } else {
      el.pinCode.textContent = "--- ---";
      el.pinExpiry.textContent = "Appears automatically when ChatGPT / Claude pairs";
    }

    var clients = state.paired_clients || [];
    if (clients.length === 0) {
      el.pairedList.innerHTML = '<div class="empty">No OAuth clients paired yet</div>';
    } else {
      var html = "";
      for (var i = 0; i < clients.length; i++) {
        var c = clients[i];
        html +=
          '<div class="paired-row">' +
          "<span>" + escapeHtml(c.client_name || c.client_id) + "</span>" +
          '<button class="btn btn-danger btn-sm" data-focusable data-revoke="' + escapeHtml(c.client_id) + '">Revoke</button>' +
          "</div>";
      }
      el.pairedList.innerHTML = html;
      var revokeBtns = el.pairedList.querySelectorAll("[data-revoke]");
      for (var j = 0; j < revokeBtns.length; j++) {
        (function (btn) {
          btn.onclick = function () {
            req("POST", "/api/oauth/revoke", { client_id: btn.getAttribute("data-revoke") }, refresh);
          };
        })(revokeBtns[j]);
      }
    }

    var logs = state.audit_log || [];
    el.logCount.textContent = logs.length + " recent";
    if (logs.length === 0) {
      el.auditList.innerHTML = '<div class="empty">Waiting for agent tool calls...</div>';
    } else {
      var lhtml = "";
      for (var k = 0; k < logs.length; k++) {
        var item = logs[k];
        var ts = (item.timestamp || "").slice(11, 19);
        var badge = item.ok
          ? '<span class="badge-ok">OK · ' + item.duration_ms + "ms</span>"
          : '<span class="badge-err">ERR</span>';
        var detail = item.summary || item.error || "";
        lhtml +=
          '<div class="audit-item">' +
          '<div class="audit-top">' +
          '<span class="audit-tool">' + escapeHtml(item.tool) + "</span>" +
          badge +
          "</div>" +
          '<div class="audit-sub">' + escapeHtml(ts + " · " + item.client + (detail ? " · " + detail : "")) + "</div>" +
          "</div>";
      }
      el.auditList.innerHTML = lhtml;
    }

    syncFocus();
  }

  function refresh() {
    req("GET", "/api/status", null, function (err, data) {
      if (err) {
        el.pill.textContent = "OFFLINE";
        el.pill.className = "pill pill-offline";
        el.btnInstallSvc.style.display = "inline-block";
        el.qrTitle.textContent = "First-Time Setup (Homebrew Channel)";
        el.qrHint.textContent = "Press 'Install & Start Service' below to install the background AI daemon (requires rooted TV).";
        el.daemonErr.textContent = "Service not running on 127.0.0.1:8766 (" + err.message + ")";
        syncFocus();
        return;
      }
      state = data;
      render();
    });
  }

  el.btnInstallSvc.onclick = function () {
    el.daemonErr.textContent = "Installing & starting webos-mcp via Homebrew Channel...";
    try {
      if (typeof PalmServiceBridge !== "undefined") {
        var bridge = new PalmServiceBridge();
        bridge.onservicecallback = function (msg) {
          el.daemonErr.textContent = "Installer finished — connecting to daemon...";
          setTimeout(refresh, 2500);
        };
        bridge.call(
          "luna://org.webosbrew.hbchannel.service/exec",
          JSON.stringify({ command: "sh /media/developer/apps/usr/palm/applications/com.github.rafelis1997.webosmcp/scripts/install_service.sh" })
        );
      } else {
        el.daemonErr.textContent = "PalmServiceBridge unavailable — run install_service.sh via SSH.";
      }
    } catch (e) {
      el.daemonErr.textContent = "Install failed: " + e.message;
    }
  };
  el.btnQrMode.onclick = function () {
    qrMode = qrMode === "remote" ? "mcp" : "remote";
    lastQRText = "";
    render();
  };

  el.btnTsRetry.onclick = function () {
    req("POST", "/api/tailscale/retry", {}, refresh);
  };
  el.btnTsLogout.onclick = function () {
    lastQRText = "";
    req("POST", "/api/tailscale/logout", {}, refresh);
  };
  el.btnReveal.onclick = function () {
    revealToken = !revealToken;
    render();
  };
  el.btnRotate.onclick = function () {
    req("POST", "/api/token/rotate", {}, refresh);
  };
  el.btnPin.onclick = function () {
    req("POST", "/api/pin/new", {}, refresh);
  };
  el.btnPause.onclick = function () {
    if (!state) return;
    req("POST", "/api/settings", { paused: !state.paused }, refresh);
  };
  el.btnToastToggle.onclick = function () {
    if (!state) return;
    req("POST", "/api/settings", { toast_on_action: !state.toast_on_action }, refresh);
  };
  el.btnPowerToggle.onclick = function () {
    if (!state) return;
    req("POST", "/api/settings", { allow_power_off: !state.allow_power_off }, refresh);
  };
  el.btnTestToast.onclick = function () {
    req("POST", "/api/test-toast", {}, function () {});
  };

  function getFocusables() {
    var all = Array.prototype.slice.call(document.querySelectorAll("[data-focusable]"));
    return all.filter(function (node) {
      return node.offsetParent !== null;
    });
  }

  function syncFocus() {
    var list = getFocusables();
    if (!list.length) return;
    if (focusIndex >= list.length) focusIndex = list.length - 1;
    if (focusIndex < 0) focusIndex = 0;
    for (var i = 0; i < list.length; i++) {
      list[i].classList.toggle("focused", i === focusIndex);
    }
  }

  document.addEventListener("keydown", function (e) {
    var list = getFocusables();
    if (e.keyCode === 461 || e.keyCode === 27) {
      window.close();
      return;
    }
    if (!list.length) return;
    if (e.keyCode === 40 || e.keyCode === 39) {
      focusIndex = (focusIndex + 1) % list.length;
      syncFocus();
      e.preventDefault();
    } else if (e.keyCode === 38 || e.keyCode === 37) {
      focusIndex = (focusIndex - 1 + list.length) % list.length;
      syncFocus();
      e.preventDefault();
    } else if (e.keyCode === 13) {
      list[focusIndex].click();
      e.preventDefault();
    }
  });

  refresh();
  setInterval(refresh, 2000);
})();
