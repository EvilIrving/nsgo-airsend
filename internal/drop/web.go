package drop

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type WebPushItem struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Text      string `json:"text,omitempty"`
	FileName  string `json:"fileName,omitempty"`
	MimeType  string `json:"mimeType,omitempty"`
	Size      int64  `json:"size,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	localPath string
	rawBytes  []byte
}

type webSubscriber struct {
	id     string
	device Device
	ch     chan WebPushItem
}

type webHub struct {
	mu          sync.Mutex
	subs        map[string]*webSubscriber
	items       map[string]WebPushItem
	order       []string
	onPeersDiff func(peers []Device)
}

func newWebHub(onPeersDiff func([]Device)) *webHub {
	return &webHub{
		subs:        map[string]*webSubscriber{},
		items:       map[string]WebPushItem{},
		onPeersDiff: onPeersDiff,
	}
}

func (h *webHub) addSub(id, alias, ip, ua string) (*webSubscriber, func()) {
	if strings.TrimSpace(alias) == "" {
		alias = guessBrowserAlias(ua)
	}
	dev := Device{
		Alias:       alias,
		Version:     Version,
		DeviceModel: "Browser",
		DeviceType:  DeviceWeb,
		Fingerprint: "WEB-" + id,
		IP:          ip,
		Protocol:    ProtocolWeb,
		LastSeen:    time.Now(),
		WebID:       id,
	}
	sub := &webSubscriber{
		id:     id,
		device: dev,
		ch:     make(chan WebPushItem, 16),
	}
	h.mu.Lock()
	h.subs[id] = sub
	recent := make([]WebPushItem, 0, len(h.order))
	for _, itemID := range h.order {
		if it, ok := h.items[itemID]; ok {
			recent = append(recent, it)
		}
	}
	peers := h.snapshotLocked()
	h.mu.Unlock()

	for _, it := range recent {
		select {
		case sub.ch <- it:
		default:
		}
	}
	if h.onPeersDiff != nil {
		h.onPeersDiff(peers)
	}

	cleanup := func() {
		h.mu.Lock()
		if cur, ok := h.subs[id]; ok && cur == sub {
			delete(h.subs, id)
		}
		next := h.snapshotLocked()
		h.mu.Unlock()
		if h.onPeersDiff != nil {
			h.onPeersDiff(next)
		}
	}
	return sub, cleanup
}

func (h *webHub) snapshotLocked() []Device {
	out := make([]Device, 0, len(h.subs))
	for _, s := range h.subs {
		d := s.device
		d.LastSeen = time.Now()
		out = append(out, d)
	}
	return out
}

func (h *webHub) Peers() []Device {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.snapshotLocked()
}

func (h *webHub) PublishText(targetWebID, text string) WebPushItem {
	item := WebPushItem{
		ID:        NewID(12),
		Kind:      "text",
		Text:      text,
		Size:      int64(len(text)),
		CreatedAt: time.Now().UnixMilli(),
	}
	h.storeAndBroadcast(targetWebID, item)
	return item
}

func (h *webHub) PublishFile(targetWebID, name, mimeType, localPath string, rawBytes []byte, size int64) WebPushItem {
	if mimeType == "" {
		mimeType = MIMEForName(name)
	}
	item := WebPushItem{
		ID:        NewID(12),
		Kind:      "file",
		FileName:  name,
		MimeType:  mimeType,
		Size:      size,
		CreatedAt: time.Now().UnixMilli(),
		localPath: localPath,
		rawBytes:  rawBytes,
	}
	h.storeAndBroadcast(targetWebID, item)
	return item
}

func (h *webHub) storeAndBroadcast(targetWebID string, item WebPushItem) {
	h.mu.Lock()
	h.items[item.ID] = item
	h.order = append(h.order, item.ID)
	if len(h.order) > 32 {
		dropID := h.order[0]
		h.order = h.order[1:]
		delete(h.items, dropID)
	}
	targets := make([]*webSubscriber, 0, len(h.subs))
	for id, sub := range h.subs {
		if targetWebID == "" || id == targetWebID {
			targets = append(targets, sub)
		}
	}
	h.mu.Unlock()

	for _, sub := range targets {
		select {
		case sub.ch <- item:
		default:
		}
	}
}

func (h *webHub) GetItem(id string) (WebPushItem, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	it, ok := h.items[id]
	return it, ok
}

func guessBrowserAlias(ua string) string {
	low := strings.ToLower(ua)
	switch {
	case strings.Contains(low, "iphone"):
		return "iPhone 网页"
	case strings.Contains(low, "ipad"):
		return "iPad 网页"
	case strings.Contains(low, "android"):
		return "Android 网页"
	case strings.Contains(low, "macintosh"):
		return "Mac 网页"
	case strings.Contains(low, "windows"):
		return "Windows 网页"
	default:
		return "浏览器直连"
	}
}

func (s *Server) serveWebIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	page := strings.ReplaceAll(webCompanionHTML, "__HOST_ALIAS__", htmlEscape(s.self().Alias))
	_, _ = io.WriteString(w, page)
}

func htmlEscape(in string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(in)
}

func (s *Server) serveWebEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	clientID := strings.TrimSpace(r.URL.Query().Get("id"))
	if clientID == "" {
		clientID = NewID(8)
	}
	alias := strings.TrimSpace(r.URL.Query().Get("name"))
	sub, cleanup := s.web.addSub(clientID, alias, clientIP(r), r.UserAgent())
	defer cleanup()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	hello, _ := json.Marshal(map[string]any{
		"hostAlias": s.self().Alias,
		"clientId":  clientID,
	})
	fmt.Fprintf(w, "event: hello\ndata: %s\n\n", hello)
	flusher.Flush()

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case item := <-sub.ch:
			b, err := json.Marshal(item)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: item\ndata: %s\n\n", b)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) serveWebText(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		Text  string `json:"text"`
		Alias string `json:"alias"`
		ID    string `json:"id"`
	}
	if err := decodeJSON(w, r, &payload, 2<<20); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	txt := strings.TrimSpace(payload.Text)
	if txt == "" {
		http.Error(w, "empty text", http.StatusBadRequest)
		return
	}
	alias := strings.TrimSpace(payload.Alias)
	if alias == "" {
		alias = guessBrowserAlias(r.UserAgent())
	}
	sender := Device{
		Alias:       alias,
		DeviceType:  DeviceWeb,
		Fingerprint: "WEB-" + payload.ID,
		IP:          clientIP(r),
		Protocol:    ProtocolWeb,
		LastSeen:    time.Now(),
	}
	if s.cfg.OnText != nil {
		s.cfg.OnText(sender, txt)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) serveWebUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rawName := r.URL.Query().Get("name")
	if rawName == "" {
		rawName = "upload-" + time.Now().Format("150405")
	}
	alias := strings.TrimSpace(r.URL.Query().Get("alias"))
	if alias == "" {
		alias = guessBrowserAlias(r.UserAgent())
	}
	clientID := strings.TrimSpace(r.URL.Query().Get("id"))
	sender := Device{
		Alias:       alias,
		DeviceType:  DeviceWeb,
		Fingerprint: "WEB-" + clientID,
		IP:          clientIP(r),
		Protocol:    ProtocolWeb,
		LastSeen:    time.Now(),
	}
	dir := s.receiveDir()
	fileDTO := File{
		ID:       NewID(8),
		FileName: filepath.Base(rawName),
		Size:     r.ContentLength,
		FileType: MIMEForName(rawName),
	}
	targets, err := PlanReceive(dir, []File{fileDTO}, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sessionID := NewID(12)
	written, hash, err := WriteFileAtomic(targets[0].Path, r.Body, -1, func(n int64) {
		if s.cfg.OnProgress != nil {
			s.cfg.OnProgress(Progress{
				SessionID:   sessionID,
				SenderAlias: sender.Alias,
				FileID:      fileDTO.ID,
				FileName:    fileDTO.FileName,
				Received:    n,
				Size:        r.ContentLength,
			})
		}
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	fileDTO.Size = written
	fileDTO.SHA256 = hash
	res := SessionResult{
		SessionID: sessionID,
		Sender:    sender,
		Status:    StatusCompleted,
		Total:     written,
		Started:   time.Now(),
		Ended:     time.Now(),
		Files: []ReceivedFile{{
			File:     fileDTO,
			Path:     targets[0].Path,
			Relative: targets[0].Relative,
			Status:   "done",
		}},
	}
	if s.cfg.OnSessionEnd != nil {
		s.cfg.OnSessionEnd(res)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "size": written, "name": filepath.Base(targets[0].Path)})
}

func (s *Server) serveWebDownload(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/web/download/")
	it, ok := s.web.GetItem(id)
	if !ok || it.Kind != "file" {
		http.NotFound(w, r)
		return
	}
	ct := it.MimeType
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	disp := "attachment"
	if r.URL.Query().Get("inline") == "1" && strings.HasPrefix(ct, "image/") {
		disp = "inline"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": it.FileName}))
	if len(it.rawBytes) > 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(it.rawBytes)))
		_, _ = w.Write(it.rawBytes)
		return
	}
	if it.localPath == "" {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(it.localPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", st.Size()))
	}
	_, _ = io.Copy(w, f)
}

const webCompanionHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<title>快传 · __HOST_ALIAS__</title>
<style>
:root{
  --bg:#f5f5f7;--card:#ffffff;--inset:#eef0f4;--text:#1d1d1f;--muted:#6e6e73;
  --accent:#0071e3;--accent-bg:rgba(0,113,227,0.09);--ok:#28cd41;--border:rgba(0,0,0,0.08);
}
@media(prefers-color-scheme:dark){
  :root{
    --bg:#000000;--card:#1c1c1e;--inset:#2c2c2e;--text:#f5f5f7;--muted:#98989d;
    --accent:#0a84ff;--accent-bg:rgba(10,132,255,0.16);--ok:#30d158;--border:rgba(255,255,255,0.1);
  }
}
*{box-sizing:border-box;-webkit-tap-highlight-color:transparent}
body{
  margin:0;padding:env(safe-area-inset-top,16px) 16px env(safe-area-inset-bottom,24px);
  font:15px/1.45 -apple-system,BlinkMacSystemFont,"SF Pro Text","PingFang SC",sans-serif;
  background:var(--bg);color:var(--text);max-width:520px;margin-inline:auto;
}
header{display:flex;align-items:center;justify-content:space-between;padding:14px 4px 12px}
.pill{display:inline-flex;align-items:center;gap:8px;padding:6px 12px;border-radius:999px;background:var(--card);border:1px solid var(--border);font-weight:600;font-size:14px}
.dot{width:8px;height:8px;border-radius:50%;background:#ff9f0a;transition:background .2s}
.dot.on{background:var(--ok)}
.drop{
  display:flex;flex-direction:column;align-items:center;justify-content:center;gap:8px;
  background:var(--card);border:1.5px dashed var(--border);border-radius:20px;
  padding:34px 20px;text-align:center;cursor:pointer;transition:transform .12s,border-color .15s,background .15s;
}
.drop.over,.drop:active{border-color:var(--accent);background:var(--accent-bg);transform:scale(0.992)}
.drop svg{width:34px;height:34px;color:var(--accent)}
.drop-title{font-size:17px;font-weight:600}
.bar-wrap{width:100%;height:5px;background:var(--inset);border-radius:99px;overflow:hidden;display:none;margin-top:6px}
.bar{height:100%;width:0%;background:var(--accent);transition:width .1s}
.composer{
  margin-top:12px;display:flex;gap:8px;background:var(--card);padding:8px;
  border-radius:16px;border:1px solid var(--border);
}
.composer input{
  flex:1;min-width:0;border:0;outline:0;background:transparent;color:var(--text);
  font-size:15px;padding:6px 8px;
}
button{
  border:0;border-radius:12px;padding:9px 15px;font-size:14px;font-weight:600;
  cursor:pointer;background:var(--accent);color:#fff;white-space:nowrap;
}
button.sec{background:var(--inset);color:var(--text)}
button:active{opacity:.78}
.feed{margin-top:16px;display:flex;flex-direction:column;gap:10px}
.item{
  background:var(--card);border:1px solid var(--border);border-radius:16px;padding:12px 14px;
  display:flex;flex-direction:column;gap:8px;
}
.row{display:flex;align-items:center;justify-content:space-between;gap:10px}
.name{font-weight:600;word-break:break-all;font-size:14px}
.txt{font-size:14px;white-space:pre-wrap;word-break:break-word;background:var(--inset);padding:10px 12px;border-radius:12px;max-height:180px;overflow:auto}
.thumb{max-width:100%;max-height:220px;border-radius:12px;object-fit:contain;background:var(--inset)}
.toast{
  position:fixed;bottom:24px;left:50%;transform:translateX(-50%);
  background:rgba(28,28,30,.92);color:#fff;padding:9px 16px;border-radius:999px;
  font-size:13px;font-weight:500;opacity:0;pointer-events:none;transition:opacity .2s;
}
.toast.show{opacity:1}
</style>
</head>
<body>
<header>
  <div class="pill"><span id="dot" class="dot"></span><span id="host">__HOST_ALIAS__</span></div>
  <button class="sec" id="pasteBtn" type="button">发剪贴板</button>
</header>

<label class="drop" id="dropZone">
  <input id="fileInput" type="file" multiple hidden>
  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="17 8 12 3 7 8"/><line x1="12" y1="3" x2="12" y2="15"/></svg>
  <div class="drop-title" id="dropTitle">点选照片或文件即传</div>
  <div class="bar-wrap" id="barWrap"><div class="bar" id="bar"></div></div>
</label>

<form class="composer" id="textForm">
  <input id="textInput" placeholder="输入或粘贴文字直达对端剪贴板…" autocomplete="off">
  <button type="submit">发送</button>
</form>

<div class="feed" id="feed"></div>
<div class="toast" id="toast"></div>

<script>
const cid = localStorage.getItem('airsend_cid') || Math.random().toString(36).slice(2,10);
localStorage.setItem('airsend_cid', cid);
const dot = document.getElementById('dot');
const hostEl = document.getElementById('host');
const feed = document.getElementById('feed');
const seen = new Set();

function notify(msg){
  const t = document.getElementById('toast');
  t.textContent = msg; t.classList.add('show');
  clearTimeout(notify._tm);
  notify._tm = setTimeout(()=>t.classList.remove('show'), 1800);
}

function connectSSE(){
  const es = new EventSource('/api/web/events?id='+encodeURIComponent(cid));
  es.addEventListener('hello', e=>{
    dot.classList.add('on');
    try{ const d = JSON.parse(e.data); if(d.hostAlias) hostEl.textContent = d.hostAlias; }catch(_){}
  });
  es.addEventListener('item', e=>{
    try{ renderItem(JSON.parse(e.data)); }catch(_){}
  });
  es.onerror = ()=>{
    dot.classList.remove('on');
    es.close();
    setTimeout(connectSSE, 1500);
  };
}
connectSSE();

function renderItem(it){
  if(!it || seen.has(it.id)) return;
  seen.add(it.id);
  const card = document.createElement('div');
  card.className = 'item';
  if(it.kind === 'text'){
    const row = document.createElement('div');
    row.className = 'row';
    const title = document.createElement('div');
    title.className = 'name';
    title.textContent = '收到文字';
    const acts = document.createElement('div');
    acts.style.display = 'flex'; acts.style.gap = '6px';
    if(/^https?:\/\/\S+$/i.test(it.text.trim())){
      const openBtn = document.createElement('button');
      openBtn.className = 'sec'; openBtn.textContent = '打开';
      openBtn.onclick = ()=>window.open(it.text.trim(), '_blank');
      acts.appendChild(openBtn);
    }
    const btn = document.createElement('button');
    btn.textContent = '复制';
    btn.onclick = ()=>copyText(it.text);
    acts.appendChild(btn);
    row.append(title, acts);
    const body = document.createElement('div');
    body.className = 'txt';
    body.textContent = it.text;
    card.append(row, body);
    if(document.hasFocus() && navigator.clipboard){
      navigator.clipboard.writeText(it.text).then(()=>notify('已自动复制收到文字')).catch(()=>{});
    }
  } else {
    const url = '/api/web/download/' + encodeURIComponent(it.id);
    const row = document.createElement('div');
    row.className = 'row';
    const title = document.createElement('div');
    title.className = 'name';
    title.textContent = it.fileName || '文件';
    const a = document.createElement('a');
    a.href = url; a.download = it.fileName || 'file';
    const btn = document.createElement('button');
    btn.textContent = '保存';
    a.appendChild(btn);
    row.append(title, a);
    card.appendChild(row);
    if((it.mimeType||'').startsWith('image/')){
      const img = document.createElement('img');
      img.className = 'thumb';
      img.src = url + '?inline=1';
      card.appendChild(img);
    }
  }
  feed.prepend(card);
}

function copyText(txt){
  if(navigator.clipboard && navigator.clipboard.writeText){
    navigator.clipboard.writeText(txt).then(()=>notify('已复制')).catch(()=>fallbackCopy(txt));
  } else { fallbackCopy(txt); }
}
function fallbackCopy(txt){
  const ta = document.createElement('textarea');
  ta.value = txt; document.body.appendChild(ta); ta.select();
  document.execCommand('copy'); ta.remove(); notify('已复制');
}

async function sendText(txt){
  txt = (txt||'').trim();
  if(!txt) return;
  const r = await fetch('/api/web/text', {
    method:'POST',
    headers:{'Content-Type':'application/json'},
    body:JSON.stringify({text:txt, id:cid})
  });
  if(r.ok){ notify('已发往对端剪贴板'); }
}

document.getElementById('textForm').onsubmit = async e=>{
  e.preventDefault();
  const inp = document.getElementById('textInput');
  const v = inp.value; inp.value = '';
  await sendText(v);
};

document.getElementById('pasteBtn').onclick = async ()=>{
  try{
    const txt = await navigator.clipboard.readText();
    if(!txt.trim()){ notify('剪贴板为空'); return; }
    await sendText(txt);
  }catch(_){
    document.getElementById('textInput').focus();
    notify('请在输入框长按粘贴');
  }
};

async function uploadFiles(files){
  if(!files || !files.length) return;
  const wrap = document.getElementById('barWrap');
  const bar = document.getElementById('bar');
  const title = document.getElementById('dropTitle');
  wrap.style.display = 'block';
  for(let i=0;i<files.length;i++){
    const f = files[i];
    title.textContent = '正在发送 ' + f.name + ' ('+(i+1)+'/'+files.length+')';
    await new Promise((resolve, reject)=>{
      const xhr = new XMLHttpRequest();
      xhr.open('POST', '/api/web/upload?id='+encodeURIComponent(cid)+'&name='+encodeURIComponent(f.name));
      xhr.upload.onprogress = ev=>{
        if(ev.lengthComputable) bar.style.width = Math.round(ev.loaded/ev.total*100)+'%';
      };
      xhr.onload = ()=> xhr.status < 300 ? resolve() : reject();
      xhr.onerror = reject;
      xhr.send(f);
    }).catch(()=>notify('发送失败: '+f.name));
  }
  bar.style.width = '100%';
  title.textContent = '点选照片或文件即传';
  setTimeout(()=>{ wrap.style.display='none'; bar.style.width='0%'; }, 400);
  notify('已发送 '+files.length+' 个文件');
}

const fi = document.getElementById('fileInput');
fi.onchange = ()=>{ uploadFiles(fi.files); fi.value=''; };
const dz = document.getElementById('dropZone');
dz.ondragover = e=>{ e.preventDefault(); dz.classList.add('over'); };
dz.ondragleave = ()=>dz.classList.remove('over');
dz.ondrop = e=>{ e.preventDefault(); dz.classList.remove('over'); uploadFiles(e.dataTransfer.files); };
</script>
</body>
</html>`
