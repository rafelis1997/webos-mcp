package remoteui

const remoteHTML = `<!doctype html>
<html lang="pt-BR">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1,user-scalable=no">
<meta name="apple-mobile-web-app-capable" content="yes">
<title>LG TV AI Remote &amp; Config</title>
<style>
*{box-sizing:border-box;margin:0;padding:0}
body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;background:#080c14;color:#f1f5f9;min-height:100vh;padding:16px 14px 40px;display:flex;justify-content:center}
.wrap{width:100%;max-width:520px;display:flex;flex-direction:column;gap:14px}
.hdr{display:flex;justify-content:space-between;align-items:center;gap:10px}
.brand{display:flex;align-items:center;gap:10px}
.logo{width:34px;height:34px;border-radius:10px;background:linear-gradient(135deg,#06b6d4,#6366f1);display:flex;align-items:center;justify-content:center;font-weight:800;font-size:13px;box-shadow:0 0 16px rgba(56,189,248,.4)}
h1{font-size:18px;font-weight:700;letter-spacing:-.01em}
.sub{font-size:11px;color:#94a3b8}
.badge{font-size:11px;font-weight:700;padding:4px 10px;border-radius:99px;background:rgba(16,185,129,.16);color:#34d399;border:1px solid rgba(52,211,153,.4);white-space:nowrap}
.badge.warn{background:rgba(245,158,11,.16);color:#fbbf24;border-color:rgba(251,191,36,.4)}
.badge.err{background:rgba(244,63,94,.16);color:#fb7185;border-color:rgba(251,113,133,.4)}
.badge.off{background:rgba(100,116,139,.18);color:#94a3b8;border-color:rgba(148,163,184,.3)}

.tabs{display:grid;grid-template-columns:1fr 1fr;gap:6px;background:#111827;padding:5px;border-radius:14px;border:1px solid #1f2937}
.tab{padding:10px;border-radius:10px;background:transparent;color:#94a3b8;font-weight:600;font-size:14px;border:none;cursor:pointer;transition:all .15s}
.tab.active{background:linear-gradient(135deg,#0284c7,#4f46e5);color:#fff;box-shadow:0 4px 14px rgba(37,99,235,.35)}

.card{background:#111827;border:1px solid #1f2937;border-radius:18px;padding:16px;display:flex;flex-direction:column;gap:12px}
.card-title{font-size:13px;font-weight:700;text-transform:uppercase;letter-spacing:.04em;color:#93c5fd;display:flex;justify-content:space-between;align-items:center}
.tip{background:rgba(56,189,248,.10);border:1px solid rgba(56,189,248,.32);border-radius:12px;padding:11px 13px;font-size:12.5px;line-height:1.45;color:#bae6fd}
.tip strong{color:#e0f2fe}
.note{background:rgba(245,158,11,.10);border:1px solid rgba(245,158,11,.32);border-radius:12px;padding:10px 12px;font-size:12px;line-height:1.45;color:#fde68a}

label{font-size:12px;color:#94a3b8;font-weight:600;display:block;margin-bottom:5px}
input,select{width:100%;padding:11px 13px;border-radius:11px;border:1px solid #334155;background:#080c14;color:#f8fafc;font-size:14px;outline:none}
input:focus,select:focus{border-color:#38bdf8}
.row{display:flex;gap:8px;align-items:center}
.row > .grow{flex:1}
button{border:none;border-radius:12px;font-weight:600;color:#fff;cursor:pointer;font-size:14px;padding:11px 14px;background:#1e293b;transition:transform .1s,opacity .15s}
button:active{transform:scale(.97)}
.btn-primary{background:linear-gradient(135deg,#0284c7,#4f46e5)}
.btn-green{background:#059669}
.btn-danger{background:#be123c}
.btn-sm{padding:8px 11px;font-size:12.5px;border-radius:10px}

.mic{width:100%;padding:20px;font-size:17px;font-weight:700;background:linear-gradient(135deg,#e11d48,#9333ea);border-radius:16px;box-shadow:0 8px 26px rgba(225,29,72,.32)}
.mic.rec{background:#dc2626;animation:pulse 1s infinite}
@keyframes pulse{0%,100%{opacity:1}50%{opacity:.65}}
.chips{display:flex;flex-wrap:wrap;gap:7px}
.chip{padding:7px 12px;border-radius:99px;background:#1e293b;border:1px solid #334155;color:#e2e8f0;font-size:12.5px;font-weight:600;cursor:pointer}
.chip:active{background:#334155}
.dpad{display:grid;grid-template-columns:repeat(3,1fr);gap:8px}
.dpad .ok{background:#e11d48}
.out{font-size:14px;color:#e2e8f0;line-height:1.48;min-height:22px;white-space:pre-wrap;background:#080c14;border:1px solid #1e293b;border-radius:12px;padding:12px}
.meta{font-size:11.5px;color:#64748b}
.mono{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:12px;word-break:break-all}

.prov-grid{display:grid;grid-template-columns:repeat(3,1fr);gap:7px}
.prov-btn{padding:10px 6px;border-radius:12px;background:#0b1220;border:1.5px solid #243045;color:#cbd5e1;font-size:12.5px;font-weight:700;text-align:center;cursor:pointer}
.prov-btn.active{border-color:#38bdf8;background:rgba(56,189,248,.16);color:#fff;box-shadow:0 0 14px rgba(56,189,248,.22)}
.key-row{display:flex;flex-direction:column;gap:6px;padding:10px;border-radius:12px;background:#0b1220;border:1px solid #1e293b}
.key-hdr{display:flex;justify-content:space-between;align-items:center;font-size:12.5px;font-weight:600}

.toggle-row{display:flex;justify-content:space-between;align-items:center;padding:9px 2px;border-bottom:1px solid #1e293b;font-size:14px}
.toggle-row:last-child{border-bottom:none}
.switch{position:relative;width:46px;height:26px;flex-shrink:0}
.switch input{opacity:0;width:0;height:0}
.slider{position:absolute;inset:0;background:#334155;border-radius:99px;cursor:pointer;transition:.2s}
.slider:before{content:"";position:absolute;height:20px;width:20px;left:3px;bottom:3px;background:#fff;border-radius:50%;transition:.2s}
.switch input:checked + .slider{background:#0284c7}
.switch input:checked + .slider:before{transform:translateX(20px)}

.qr-box{display:flex;flex-direction:column;align-items:center;gap:10px;padding:12px;background:#0b1220;border:1px solid #1e293b;border-radius:14px;text-align:center}
.qr-box img{width:190px;height:190px;border-radius:12px;background:#fff;padding:8px}
.glossary-list{display:flex;flex-wrap:wrap;gap:7px}
.g-chip{display:inline-flex;align-items:center;gap:6px;background:#1e293b;border:1px solid #334155;padding:6px 10px;border-radius:99px;font-size:12.5px}
.g-chip button{padding:0 4px;background:transparent;color:#fb7185;font-size:14px;line-height:1}
.list-item{display:flex;justify-content:space-between;align-items:center;padding:9px 11px;border-radius:11px;background:#0b1220;border:1px solid #1e293b;font-size:12.5px;gap:8px}
.pin-big{font-size:28px;font-weight:800;letter-spacing:.12em;color:#38bdf8;font-family:ui-monospace,monospace}
.toast{position:fixed;bottom:18px;left:50%;transform:translateX(-50%);background:#0f172a;border:1px solid #38bdf8;color:#f8fafc;padding:10px 18px;border-radius:99px;font-size:13px;font-weight:600;box-shadow:0 10px 30px rgba(0,0,0,.6);opacity:0;pointer-events:none;transition:opacity .2s;z-index:99}
.toast.show{opacity:1}
.hidden{display:none!important}
</style>
</head>
<body>
<div class="wrap">
  <div class="hdr">
    <div class="brand">
      <div class="logo">TV</div>
      <div>
        <h1>LG TV AI Control</h1>
        <div class="sub" id="hdr-sub">Conectando...</div>
      </div>
    </div>
    <span id="hdr-badge" class="badge off">Offline</span>
  </div>

  <!-- Auth gate -->
  <div class="card hidden" id="auth-card">
    <div class="card-title">Autenticação</div>
    <div class="meta">Cole o Bearer token exibido no app da TV (salvo apenas neste aparelho).</div>
    <input id="tok-in" type="password" placeholder="wos_..." onkeydown="if(event.key==='Enter')saveTok()">
    <button class="btn-primary" onclick="saveTok()">Entrar</button>
  </div>

  <div class="tabs" id="tabs-bar">
    <button class="tab active" id="tab-ctrl" onclick="switchTab('ctrl')">Controle</button>
    <button class="tab" id="tab-cfg" onclick="switchTab('cfg')">Configurações</button>
  </div>

  <!-- ==================== TAB 1: CONTROLE ==================== -->
  <div id="view-ctrl" style="display:flex;flex-direction:column;gap:14px">
    <div class="card">
      <button id="mic-btn" class="mic" onclick="toggleMic()">Tocar para Falar</button>
      <div class="row">
        <input id="cmd-in" class="grow" type="text" placeholder="Ex: Em qual streaming tem Interestelar?" onkeydown="if(event.key==='Enter')sendText()">
        <button class="btn-primary" onclick="sendText()">Enviar</button>
      </div>
      <div class="chips">
        <span class="chip" onclick="quickAsk('Modo cinema')">🎬 Cinema</span>
        <span class="chip" onclick="quickAsk('Modo PS5')">🎮 PS5</span>
        <span class="chip" onclick="quickAsk('Modo noite')">🌙 Noite</span>
        <span class="chip" onclick="quickAsk('Apaga a tela')">🔇 Só Áudio</span>
        <span class="chip" onclick="quickAsk('Abre o PC')">💻 Acordar PC</span>
        <span class="chip" onclick="quickAsk('Que jogo ou vídeo está passando agora?')">👁️ O que passa?</span>
      </div>
      <div id="out" class="out">Pronto para comandos de voz ou texto.</div>
      <div id="meta" class="meta"></div>
    </div>

    <div class="card">
      <div class="dpad">
        <button onclick="q('BACK')">Voltar</button>
        <button onclick="q('UP')">▲</button>
        <button onclick="q('HOME')">Home</button>
        <button onclick="q('LEFT')">◀</button>
        <button class="ok" onclick="q('ENTER')">OK</button>
        <button onclick="q('RIGHT')">▶</button>
        <button onclick="q('VOLUMEDOWN')">Vol -</button>
        <button onclick="q('DOWN')">▼</button>
        <button onclick="q('VOLUMEUP')">Vol +</button>
      </div>
      <div class="row">
        <button class="grow" onclick="q('PLAY')">Play</button>
        <button class="grow" onclick="q('PAUSE')">Pause</button>
        <button class="grow" onclick="q('MUTE')">Mudo</button>
        <button class="btn-sm" onclick="resetTok()">Trocar Token</button>
      </div>
    </div>
  </div>

  <!-- ==================== TAB 2: CONFIGURAÇÕES ==================== -->
  <div id="view-cfg" class="hidden" style="display:flex;flex-direction:column;gap:14px">

    <!-- 1. AI Providers & Model Selection -->
    <div class="card">
      <div class="card-title">
        <span>Inteligência Artificial &amp; Modelos</span>
        <span id="ai-active-pill" class="badge">Google</span>
      </div>

      <div class="tip">
        <strong>⚡ Dica de velocidade:</strong> para controlar a TV por voz com respostas quase instantâneas, use sempre um <strong>modelo leve e rápido</strong> — recomendamos <strong>Gemini 3.5 Flash-Lite</strong> (gratuito no Google AI Studio e com áudio nativo no controle), <strong>Claude Haiku 4.5</strong> ou <strong>GPT-4.1 Mini</strong>. Modelos pesados/raciocínio deixam os comandos lentos.
      </div>

      <div>
        <label>Provedor ativo</label>
        <div class="prov-grid">
          <div class="prov-btn" id="prov-google" onclick="selectProvider('google')">Google Gemini</div>
          <div class="prov-btn" id="prov-anthropic" onclick="selectProvider('anthropic')">Claude</div>
          <div class="prov-btn" id="prov-openai" onclick="selectProvider('openai')">OpenAI GPT</div>
        </div>
      </div>

      <div>
        <label>Modelo</label>
        <select id="model-select" onchange="onModelSelectChange()"></select>
      </div>
      <div id="custom-model-wrap" class="hidden">
        <label>Nome exato do modelo personalizado</label>
        <input id="custom-model-in" type="text" placeholder="Ex: gemini-2.5-flash-lite">
      </div>

      <div id="claude-audio-note" class="note hidden">
        <strong>Áudio do Magic Remote com Claude:</strong> a API da Anthropic não recebe áudio WAV direto. Comandos de texto funcionam normalmente, e se você também salvar uma chave gratuita do Google Gemini ou da OpenAI abaixo, o microfone do controle transcreve automaticamente e envia para o Claude!
      </div>

      <div class="key-row">
        <div class="key-hdr">
          <span>Google Gemini API Key</span>
          <span id="st-google-key" class="badge off">Não configurada</span>
        </div>
        <div class="row">
          <input id="in-google-key" class="grow" type="password" placeholder="AIza... (cole para salvar/atualizar)">
          <button class="btn-sm" onclick="clearKey('google')">Limpar</button>
        </div>
      </div>

      <div class="key-row">
        <div class="key-hdr">
          <span>Anthropic (Claude) API Key</span>
          <span id="st-anthropic-key" class="badge off">Não configurada</span>
        </div>
        <div class="row">
          <input id="in-anthropic-key" class="grow" type="password" placeholder="sk-ant-... (cole para salvar/atualizar)">
          <button class="btn-sm" onclick="clearKey('anthropic')">Limpar</button>
        </div>
      </div>

      <div class="key-row">
        <div class="key-hdr">
          <span>OpenAI (GPT) API Key</span>
          <span id="st-openai-key" class="badge off">Não configurada</span>
        </div>
        <div class="row">
          <input id="in-openai-key" class="grow" type="password" placeholder="sk-... (cole para salvar/atualizar)">
          <button class="btn-sm" onclick="clearKey('openai')">Limpar</button>
        </div>
      </div>

      <button class="btn-primary" onclick="saveAIConfig()">Salvar IA &amp; Chaves</button>
    </div>

    <!-- 2. Tailscale Funnel -->
    <div class="card">
      <div class="card-title">
        <span>Tailscale Funnel (Acesso Externo HTTPS)</span>
        <span id="ts-badge" class="badge off">...</span>
      </div>
      <div class="toggle-row">
        <span>Ativar Tailscale Funnel embarcado</span>
        <label class="switch"><input id="ts-enabled" type="checkbox"><span class="slider"></span></label>
      </div>
      <div>
        <label>Hostname na Tailnet (MagicDNS)</label>
        <div class="row">
          <input id="ts-host" class="grow" type="text" placeholder="lg-tv">
          <button class="btn-primary btn-sm" onclick="saveTailscale()">Aplicar</button>
        </div>
      </div>
      <div id="ts-login-box" class="qr-box hidden">
        <div style="font-size:13px;font-weight:700;color:#fbbf24">Login Tailscale necessário</div>
        <img id="ts-qr" alt="Tailscale Login QR">
        <a id="ts-auth-link" href="#" target="_blank" rel="noopener" style="color:#38bdf8;font-size:13px;font-weight:700;text-decoration:none">Abrir Link de Autorização Tailscale ↗</a>
        <div id="ts-auth-url" class="mono meta"></div>
      </div>
      <div id="ts-public-box" class="hidden">
        <label>URL Pública HTTPS (Remote &amp; MCP)</label>
        <div class="list-item">
          <span id="ts-public-url" class="mono"></span>
          <button class="btn-sm" onclick="copyText(document.getElementById('ts-public-url').textContent)">Copiar</button>
        </div>
      </div>
      <div id="ts-err" class="meta" style="color:#fb7185"></div>
      <div class="row">
        <button class="grow btn-sm" onclick="tsAction('retry')">Reconectar Funnel</button>
        <button class="grow btn-danger btn-sm" onclick="tsAction('logout')">Desconectar / Trocar Conta</button>
      </div>
    </div>

    <!-- 3. Comportamento, Voz & Timer -->
    <div class="card">
      <div class="card-title"><span>Comportamento, Controle &amp; Timer</span></div>
      <div class="toggle-row">
        <span>Pausar Assistente / MCP</span>
        <label class="switch"><input id="cfg-paused" type="checkbox" onchange="saveBehavior()"><span class="slider"></span></label>
      </div>
      <div class="toggle-row">
        <span>Mostrar Toast nas Ações</span>
        <label class="switch"><input id="cfg-toast" type="checkbox" onchange="saveBehavior()"><span class="slider"></span></label>
      </div>
      <div class="toggle-row">
        <span>Permitir Desligar TV (power_off)</span>
        <label class="switch"><input id="cfg-power" type="checkbox" onchange="saveBehavior()"><span class="slider"></span></label>
      </div>
      <div class="list-item">
        <div>
          <div style="font-weight:600">Botão Alexa (Magic Remote)</div>
          <div id="mv-status" class="meta">Verificando...</div>
        </div>
        <button class="btn-sm btn-primary" onclick="previewOverlay()">Testar Overlay</button>
      </div>
      <div class="list-item" id="sleep-row">
        <div>
          <div style="font-weight:600">Sleep Timer</div>
          <div id="sleep-status" class="meta">Nenhum timer ativo</div>
        </div>
        <button id="btn-cancel-sleep" class="btn-sm btn-danger hidden" onclick="cancelSleep()">Cancelar</button>
      </div>
    </div>

    <!-- 4. Dicionário de Voz -->
    <div class="card">
      <div class="card-title"><span>Dicionário de Voz (Canais &amp; Termos)</span></div>
      <div class="meta">Ensina nomes próprios ou apelidos para o reconhecimento de voz acertar de primeira.</div>
      <div id="glossary-list" class="glossary-list"></div>
      <div class="row">
        <input id="g-term" class="grow" type="text" placeholder="Nome correto (ex: Alanzoka)">
        <input id="g-alias" class="grow" type="text" placeholder="Como soa (opcional)">
      </div>
      <button class="btn-sm btn-primary" onclick="addGlossary()">Adicionar ao Dicionário</button>
    </div>

    <!-- 5. Wake-on-LAN (PC / Moonlight) -->
    <div class="card">
      <div class="card-title"><span>Wake-on-LAN (PC / Moonlight)</span></div>
      <div id="wol-detected" class="meta">Verificando Moonlight...</div>
      <div class="row">
        <input id="wol-mac" class="grow" type="text" placeholder="MAC (ex: aa:bb:cc:dd:ee:ff)">
        <input id="wol-bcast" class="grow" type="text" placeholder="Broadcast (ex: 192.168.1.255)">
      </div>
      <div class="row">
        <button class="grow btn-sm btn-primary" onclick="saveWoL()">Salvar WoL</button>
        <button class="grow btn-sm btn-green" onclick="testWoL()">Acordar PC Agora</button>
      </div>
    </div>

    <!-- 6. ChatGPT / Claude MCP Pairing & Token -->
    <div class="card">
      <div class="card-title"><span>Pareamento MCP (ChatGPT · Claude)</span></div>
      <div class="list-item">
        <div><div class="meta">URL MCP (LAN)</div><div id="mcp-lan-url" class="mono">—</div></div>
        <button class="btn-sm" onclick="copyText(document.getElementById('mcp-lan-url').textContent)">Copiar</button>
      </div>
      <div class="list-item">
        <div>
          <div class="meta">PIN de Pareamento OAuth (6 dígitos)</div>
          <div id="pin-val" class="pin-big">--- ---</div>
          <div id="pin-exp" class="meta"></div>
        </div>
        <button class="btn-sm btn-primary" onclick="genPIN()">Gerar PIN</button>
      </div>
      <div id="paired-clients"></div>
      <div class="row">
        <button class="grow btn-sm" onclick="rotateToken()">Rotacionar Token</button>
        <button class="grow btn-sm btn-danger" onclick="resetTok()">Sair deste Aparelho</button>
      </div>
    </div>

    <!-- 7. Atividade Recente -->
    <div class="card">
      <div class="card-title">
        <span>Atividade Recente</span>
        <button class="btn-sm" onclick="loadStatus()">Atualizar</button>
      </div>
      <div id="audit-list" style="display:flex;flex-direction:column;gap:6px"></div>
    </div>
  </div>
</div>

<div id="toast" class="toast"></div>

<script>
const K="webos_mcp_tok";
if(location.hash.startsWith("#token=")){
  localStorage.setItem(K,decodeURIComponent(location.hash.slice(7)));
  history.replaceState(null,"",location.pathname);
}
const MODELS={
  google:[
    {id:"gemini-3.5-flash-lite",label:"gemini-3.5-flash-lite (Recomendado · Leve, Rápido & Grátis)"},
    {id:"gemini-2.5-flash-lite",label:"gemini-2.5-flash-lite (Leve & Rápido)"},
    {id:"gemini-2.5-flash",label:"gemini-2.5-flash (Equilibrado)"},
    {id:"gemini-2.5-pro",label:"gemini-2.5-pro (Mais lento · Avançado)"},
    {id:"__custom__",label:"Outro modelo (personalizado)..."}
  ],
  anthropic:[
    {id:"claude-haiku-4-5",label:"claude-haiku-4-5 (Recomendado · Leve & Rápido)"},
    {id:"claude-3-5-haiku-latest",label:"claude-3-5-haiku-latest (Leve & Rápido)"},
    {id:"claude-sonnet-4-5",label:"claude-sonnet-4-5 (Equilibrado)"},
    {id:"__custom__",label:"Outro modelo (personalizado)..."}
  ],
  openai:[
    {id:"gpt-4.1-mini",label:"gpt-4.1-mini (Recomendado · Leve & Rápido)"},
    {id:"gpt-4o-mini",label:"gpt-4o-mini (Ultraleve & Barato)"},
    {id:"gpt-5-mini",label:"gpt-5-mini (Rápido)"},
    {id:"gpt-4.1",label:"gpt-4.1 (Mais lento · Avançado)"},
    {id:"__custom__",label:"Outro modelo (personalizado)..."}
  ]
};

let state=null, selectedProvider="google", activeTab="ctrl", cfgDirty=false;
function tok(){return localStorage.getItem(K)||""}
function showToast(msg){
  const t=document.getElementById("toast");
  t.textContent=msg;t.classList.add("show");
  setTimeout(()=>t.classList.remove("show"),2400);
}
function syncAuth(){
  const has=!!tok();
  document.getElementById("auth-card").classList.toggle("hidden",has);
  document.getElementById("tabs-bar").classList.toggle("hidden",!has);
  document.getElementById("view-ctrl").classList.toggle("hidden",!has||activeTab!=="ctrl");
  document.getElementById("view-cfg").classList.toggle("hidden",!has||activeTab!=="cfg");
}
function switchTab(t){
  activeTab=t;
  document.getElementById("tab-ctrl").classList.toggle("active",t==="ctrl");
  document.getElementById("tab-cfg").classList.toggle("active",t==="cfg");
  syncAuth();
  if(t==="cfg")loadStatus(true);
}
function saveTok(){
  const v=document.getElementById("tok-in").value.trim();
  if(!v)return;
  localStorage.setItem(K,v);
  document.getElementById("tok-in").value="";
  syncAuth();
  loadStatus(true);
}
function resetTok(){localStorage.removeItem(K);syncAuth();}

async function api(method,path,body){
  const opts={method,headers:{"Authorization":"Bearer "+tok()}};
  if(body!==undefined){opts.headers["Content-Type"]="application/json";opts.body=JSON.stringify(body);}
  const r=await fetch(path,opts);
  const d=await r.json().catch(()=>({error:"HTTP "+r.status}));
  if(r.status===401){showToast("Token inválido");resetTok();throw new Error("unauthorized");}
  if(!r.ok)throw new Error(d.error||("HTTP "+r.status));
  return d;
}

function selectProvider(p,preferredModel){
  selectedProvider=p;
  ["google","anthropic","openai"].forEach(id=>{
    document.getElementById("prov-"+id).classList.toggle("active",id===p);
  });
  document.getElementById("claude-audio-note").classList.toggle("hidden",p!=="anthropic");
  const sel=document.getElementById("model-select");
  const list=MODELS[p]||MODELS.google;
  sel.innerHTML="";
  list.forEach(m=>{
    const o=document.createElement("option");
    o.value=m.id;o.textContent=m.label;sel.appendChild(o);
  });
  if(preferredModel){
    const found=list.some(m=>m.id===preferredModel);
    if(found){
      sel.value=preferredModel;
      document.getElementById("custom-model-wrap").classList.add("hidden");
    }else{
      sel.value="__custom__";
      document.getElementById("custom-model-in").value=preferredModel;
      document.getElementById("custom-model-wrap").classList.remove("hidden");
    }
  }else{
    sel.value=list[0].id;
    document.getElementById("custom-model-wrap").classList.add("hidden");
  }
}
function onModelSelectChange(){
  const isCustom=document.getElementById("model-select").value==="__custom__";
  document.getElementById("custom-model-wrap").classList.toggle("hidden",!isCustom);
}

async function loadStatus(forcePopulate){
  if(!tok())return;
  try{
    const d=await api("GET","/remote/api/status");
    state=d;
    renderStatus(forcePopulate);
  }catch(e){
    document.getElementById("hdr-badge").textContent="Offline";
    document.getElementById("hdr-badge").className="badge err";
  }
}

function setKeyBadge(id,isSet){
  const el=document.getElementById(id);
  el.textContent=isSet?"✓ Configurada":"Não configurada";
  el.className="badge "+(isSet?"":"off");
}

function renderStatus(forcePopulate){
  if(!state)return;
  const provNames={google:"Google",anthropic:"Claude",openai:"OpenAI"};
  const pLabel=provNames[state.ai_provider]||state.ai_provider;
  document.getElementById("hdr-sub").textContent=pLabel+" · "+state.ai_model+" · "+state.tv_ip;
  const hb=document.getElementById("hdr-badge");
  if(state.paused){hb.textContent="Pausado";hb.className="badge warn";}
  else{hb.textContent="Online";hb.className="badge";}

  document.getElementById("ai-active-pill").textContent=pLabel;
  setKeyBadge("st-google-key",state.google_key_set);
  setKeyBadge("st-anthropic-key",state.anthropic_key_set);
  setKeyBadge("st-openai-key",state.openai_key_set);

  if(forcePopulate||!cfgDirty){
    selectProvider(state.ai_provider||"google",state.ai_model||"");
    document.getElementById("ts-enabled").checked=!!state.tailscale_enabled;
    document.getElementById("ts-host").value=state.tailscale_hostname||"lg-tv";
    document.getElementById("cfg-paused").checked=!!state.paused;
    document.getElementById("cfg-toast").checked=!!state.toast_on_action;
    document.getElementById("cfg-power").checked=!!state.allow_power_off;
    if(state.wol&&state.wol.source==="config"){
      document.getElementById("wol-mac").value=state.wol.mac||"";
      document.getElementById("wol-bcast").value=state.wol.broadcast||"";
    }
    cfgDirty=true;
  }

  // Tailscale UI
  const ts=state.tailscale||{};
  const tsb=document.getElementById("ts-badge");
  const stMap={
    running_funnel:["FUNNEL ATIVO","badge"],
    running_tailnet_only:["TAILNET ONLY","badge warn"],
    needs_login:["LOGIN NECESSÁRIO","badge warn"],
    starting:["CONECTANDO...","badge warn"],
    disabled:["DESATIVADO","badge off"],
    error:["ERRO","badge err"]
  };
  const pair=stMap[ts.state]||[ts.state||"OFF","badge off"];
  tsb.textContent=pair[0];tsb.className=pair[1];

  const loginBox=document.getElementById("ts-login-box");
  if(ts.state==="needs_login"&&ts.auth_url){
    loginBox.classList.remove("hidden");
    document.getElementById("ts-auth-link").href=ts.auth_url;
    document.getElementById("ts-auth-url").textContent=ts.auth_url;
    document.getElementById("ts-qr").src="/remote/api/qr?token="+encodeURIComponent(tok())+"&text="+encodeURIComponent(ts.auth_url);
  }else{
    loginBox.classList.add("hidden");
  }

  const pubBox=document.getElementById("ts-public-box");
  const pubUrl=ts.public_url||state.public_url||"";
  if(pubUrl){
    pubBox.classList.remove("hidden");
    document.getElementById("ts-public-url").textContent=pubUrl.replace(/\/$/,"")+"/remote";
  }else{
    pubBox.classList.add("hidden");
  }
  document.getElementById("ts-err").textContent=ts.error?("Detalhe: "+ts.error):"";

  // Magic voice & sleep timer
  const mv=state.magic_voice||{};
  document.getElementById("mv-status").textContent=mv.active?("Ativo em "+(mv.device_path||"evdev")):"Inativo";
  const sl=state.sleep_timer||{};
  const cancelBtn=document.getElementById("btn-cancel-sleep");
  if(sl.active){
    const mins=Math.ceil((sl.remaining_seconds||0)/60);
    document.getElementById("sleep-status").textContent=(sl.action==="screen_off"?"Apagar tela":"Desligar TV")+" em ~"+mins+" min";
    cancelBtn.classList.remove("hidden");
  }else{
    document.getElementById("sleep-status").textContent="Nenhum timer ativo";
    cancelBtn.classList.add("hidden");
  }

  // Glossary
  const gl=state.voice_glossary||[];
  const gEl=document.getElementById("glossary-list");
  gEl.innerHTML="";
  if(gl.length===0){
    gEl.innerHTML='<span class="meta">Nenhum termo personalizado salvo ainda.</span>';
  }else{
    gl.forEach(item=>{
      const base=item.indexOf(" (")>0?item.slice(0,item.indexOf(" (")):item;
      const chip=document.createElement("span");
      chip.className="g-chip";
      const txt=document.createElement("span");txt.textContent=item;
      const btn=document.createElement("button");btn.textContent="×";
      btn.onclick=()=>removeGlossary(base);
      chip.appendChild(txt);chip.appendChild(btn);gEl.appendChild(chip);
    });
  }

  // WoL
  const w=state.wol||{};
  document.getElementById("wol-detected").textContent=w.configured
    ?("Ativo ("+(w.source==="moonlight"?"auto-detectado do Moonlight":"manual")+"): "+(w.hostname?w.hostname+" · ":"")+w.mac+(w.broadcast?" · "+w.broadcast:""))
    :"Nenhum PC detectado. Informe o MAC do seu PC abaixo.";

  // MCP Pairing
  document.getElementById("mcp-lan-url").textContent=state.lan_mcp_url||"—";
  if(state.pairing_pin&&state.pairing_pin.code){
    document.getElementById("pin-val").textContent=state.pairing_pin.code;
    document.getElementById("pin-exp").textContent="Expira em "+state.pairing_pin.expires_in+"s";
  }else{
    document.getElementById("pin-val").textContent="--- ---";
    document.getElementById("pin-exp").textContent="Use ao conectar o ChatGPT ou Claude via OAuth";
  }
  const pcEl=document.getElementById("paired-clients");
  pcEl.innerHTML="";
  (state.paired_clients||[]).forEach(c=>{
    const row=document.createElement("div");row.className="list-item";
    const sp=document.createElement("span");sp.textContent=c.client_name||c.client_id;
    const rb=document.createElement("button");rb.className="btn-sm btn-danger";rb.textContent="Revogar";
    rb.onclick=()=>revokeOAuth(c.client_id);
    row.appendChild(sp);row.appendChild(rb);pcEl.appendChild(row);
  });

  // Audit log
  const al=document.getElementById("audit-list");
  al.innerHTML="";
  const logs=(state.audit_log||[]).slice(0,10);
  if(logs.length===0){al.innerHTML='<span class="meta">Nenhuma chamada registrada ainda.</span>';}
  logs.forEach(item=>{
    const row=document.createElement("div");row.className="list-item";
    const left=document.createElement("div");
    left.innerHTML='<div style="font-weight:600">'+esc(item.tool)+'</div><div class="meta">'+esc((item.timestamp||"").slice(11,19)+" · "+(item.summary||item.error||""))+'</div>';
    const right=document.createElement("span");
    right.className="badge "+(item.ok?"":"err");
    right.textContent=item.ok?(item.duration_ms+"ms"):"ERR";
    row.appendChild(left);row.appendChild(right);al.appendChild(row);
  });
}

function esc(s){return String(s||"").replace(/&/g,"&amp;").replace(/</g,"&lt;").replace(/>/g,"&gt;")}
function copyText(t){navigator.clipboard&&navigator.clipboard.writeText(t).then(()=>showToast("Copiado!")).catch(()=>{})}

async function saveAIConfig(){
  let model=document.getElementById("model-select").value;
  if(model==="__custom__")model=document.getElementById("custom-model-in").value.trim();
  const payload={ai_provider:selectedProvider,ai_model:model};
  const gk=document.getElementById("in-google-key").value.trim();
  const ak=document.getElementById("in-anthropic-key").value.trim();
  const ok=document.getElementById("in-openai-key").value.trim();
  if(gk)payload.google_api_key=gk;
  if(ak)payload.anthropic_api_key=ak;
  if(ok)payload.openai_api_key=ok;
  try{
    await api("POST","/remote/api/settings",payload);
    document.getElementById("in-google-key").value="";
    document.getElementById("in-anthropic-key").value="";
    document.getElementById("in-openai-key").value="";
    showToast("IA & chaves salvas!");
    loadStatus(true);
  }catch(e){showToast("Erro: "+e.message);}
}

async function clearKey(which){
  const p={};
  if(which==="google")p.google_api_key="";
  if(which==="anthropic")p.anthropic_api_key="";
  if(which==="openai")p.openai_api_key="";
  try{await api("POST","/remote/api/settings",p);showToast("Chave removida");loadStatus(true);}
  catch(e){showToast("Erro: "+e.message);}
}

async function saveTailscale(){
  const enabled=document.getElementById("ts-enabled").checked;
  const hostname=document.getElementById("ts-host").value.trim()||"lg-tv";
  try{
    await api("POST","/remote/api/settings",{tailscale_enabled:enabled,tailscale_hostname:hostname});
    showToast("Tailscale atualizado!");
    setTimeout(()=>loadStatus(true),1500);
  }catch(e){showToast("Erro: "+e.message);}
}

async function tsAction(act){
  try{
    await api("POST","/remote/api/tailscale/"+act,{});
    showToast(act==="logout"?"Gerando novo login Tailscale...":"Reconectando Funnel...");
    setTimeout(()=>loadStatus(true),2500);
  }catch(e){showToast("Erro: "+e.message);}
}

async function saveBehavior(){
  try{
    await api("POST","/remote/api/settings",{
      paused:document.getElementById("cfg-paused").checked,
      toast_on_action:document.getElementById("cfg-toast").checked,
      allow_power_off:document.getElementById("cfg-power").checked
    });
    showToast("Preferências salvas");
    loadStatus(false);
  }catch(e){showToast("Erro: "+e.message);}
}

async function previewOverlay(){
  try{await api("POST","/remote/api/voice/preview",{});showToast("Overlay disparado na TV!");}
  catch(e){showToast("Erro: "+e.message);}
}
async function cancelSleep(){
  try{await api("POST","/remote/api/sleep/cancel",{});showToast("Timer cancelado");loadStatus(false);}
  catch(e){showToast("Erro: "+e.message);}
}
async function addGlossary(){
  const term=document.getElementById("g-term").value.trim();
  const alias=document.getElementById("g-alias").value.trim();
  if(!term)return;
  try{
    await api("POST","/remote/api/glossary/add",{term,alias});
    document.getElementById("g-term").value="";
    document.getElementById("g-alias").value="";
    showToast("Salvo no dicionário!");
    loadStatus(false);
  }catch(e){showToast("Erro: "+e.message);}
}
async function removeGlossary(term){
  try{await api("POST","/remote/api/glossary/remove",{term});showToast("Removido");loadStatus(false);}
  catch(e){showToast("Erro: "+e.message);}
}
async function saveWoL(){
  const wol_mac=document.getElementById("wol-mac").value.trim();
  const wol_broadcast=document.getElementById("wol-bcast").value.trim();
  try{await api("POST","/remote/api/settings",{wol_mac,wol_broadcast});showToast("WoL salvo!");loadStatus(false);}
  catch(e){showToast("Erro: "+e.message);}
}
async function testWoL(){
  try{const r=await api("POST","/remote/api/wol/test",{});showToast("Pacote WoL enviado para "+r.mac);}
  catch(e){showToast("Erro: "+e.message);}
}
async function genPIN(){
  try{await api("POST","/remote/api/pin/new",{});showToast("PIN gerado na TV!");loadStatus(false);}
  catch(e){showToast("Erro: "+e.message);}
}
async function revokeOAuth(id){
  try{await api("POST","/remote/api/oauth/revoke",{client_id:id});showToast("Cliente revogado");loadStatus(false);}
  catch(e){showToast("Erro: "+e.message);}
}
async function rotateToken(){
  if(!confirm("Gerar um novo token? Outros aparelhos precisarão do novo token."))return;
  try{
    const r=await api("POST","/remote/api/token/rotate",{});
    if(r.static_token){localStorage.setItem(K,r.static_token);showToast("Token rotacionado e atualizado aqui!");}
  }catch(e){showToast("Erro: "+e.message);}
}

// --- Remote Controls ---
async function q(btn){
  if(!tok()){syncAuth();return}
  fetch("/quick",{method:"POST",headers:{"Authorization":"Bearer "+tok(),"Content-Type":"application/json"},body:JSON.stringify({button:btn})});
}
function quickAsk(txt){document.getElementById("cmd-in").value=txt;sendText();}
async function sendText(){
  const inp=document.getElementById("cmd-in");
  const text=inp.value.trim();
  if(!text||!tok()){syncAuth();return}
  inp.value="";
  setStatus("Executando na TV...","");
  const r=await fetch("/ask",{method:"POST",headers:{"Authorization":"Bearer "+tok(),"Content-Type":"application/json"},body:JSON.stringify({text})});
  showRes(r);
}
let recorder=null,chunks=[],stream=null;
async function toggleMic(){
  const btn=document.getElementById("mic-btn");
  if(recorder&&recorder.state==="recording"){
    recorder.stop();btn.classList.remove("rec");btn.textContent="Enviando áudio...";return;
  }
  if(!tok()){syncAuth();return}
  try{
    stream=await navigator.mediaDevices.getUserMedia({audio:true});
    chunks=[];
    const mime=MediaRecorder.isTypeSupported("audio/webm;codecs=opus")?"audio/webm;codecs=opus":(MediaRecorder.isTypeSupported("audio/mp4")?"audio/mp4":"");
    recorder=mime?new MediaRecorder(stream,{mimeType:mime}):new MediaRecorder(stream);
    recorder.ondataavailable=e=>{if(e.data.size>0)chunks.push(e.data)};
    recorder.onstop=async()=>{
      stream.getTracks().forEach(t=>t.stop());
      const blob=new Blob(chunks,{type:recorder.mimeType||"audio/webm"});
      setStatus("Ouvindo e executando na TV...","");
      const r=await fetch("/ask",{method:"POST",headers:{"Authorization":"Bearer "+tok(),"Content-Type":blob.type||"audio/webm"},body:blob});
      btn.textContent="Tocar para Falar";
      showRes(r);
    };
    recorder.start();btn.classList.add("rec");btn.textContent="Gravando... toque para enviar";
  }catch(e){setStatus("Erro no microfone: "+e.message,"")}
}
function setStatus(t,m){document.getElementById("out").textContent=t;document.getElementById("meta").textContent=m}
async function showRes(r){
  const d=await r.json().catch(()=>({error:"HTTP "+r.status}));
  if(!r.ok){setStatus("Erro: "+(d.error||r.status),"");return}
  const acts=(d.actions||[]).map(a=>a.tool+(a.summary?"("+a.summary+")":"")).join(" -> ");
  setStatus(d.reply||"Feito!",(d.model?d.model+" · ":"")+(d.total_ms||0)+" ms"+(acts?" · "+acts:""));
}

syncAuth();
if(tok())loadStatus(true);
setInterval(()=>{if(tok()&&activeTab==="cfg")loadStatus(false)},4000);
</script>
</body>
</html>`
