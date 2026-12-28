(function(){

  'use strict';
  const VERM = '#FF4D2E', ALA = '#F7F7F5', GRAY = '#A1A1AA';
  const NS = 'http://www.w3.org/2000/svg';
  const qs = new URLSearchParams(location.search);

  // Motion & physics constants (calm Bitcoin-Node pace)
  const AUTO_ROT_DEG_PER_SEC = 3.2;     // calm ambient drift (~3.2 deg/sec)
  const INERTIA_DECAY = 5.4;            // smooth light inertia decay
  const RESUME_PAUSE_MS = 3500;         // pause after inertia settles before auto-rot resumes
  const RESUME_RAMP_MS = 1600;          // gentle ease-in back to ambient speed
  const RESET_TWEEN_MS = 640;           // smooth reset-view interpolation

  const motionQuery = window.matchMedia('(prefers-reduced-motion: reduce)');
  let reducedMotion = motionQuery.matches;

  const rawView = (qs.get('view') || '').toLowerCase();
  let currentView = rawView === 'orbit' ? 'orbit' : 'globe';
  let latestStatus = null;
  let lastBlockSeen = null;
  let blockPulseUntil = 0;

  // World geometry & precomputed land dots
  let worldLand = null;
  let worldCountries = [];
  let landDots = [];
  const graticuleGeo = d3.geoGraticule().step([15, 15])();

  // Globe camera & interaction state (preserved across /api/status polls)
  let homeRot = [74, -21, 0];
  let globeRot = homeRot.slice();
  let hasInitializedHome = false;
  let userMovedGlobe = false;
  let dragging = false;
  let dragLast = null;
  let dragLastTime = 0;
  let velLon = 0, velLat = 0;
  let resumeAt = 0;                     // performance.now() timestamp when auto-rot may resume
  let resetTween = null;                // {fromLon, fromLat, toLon, toLat, start, dur}

  // Hover & focus state (shared across Globe, Orbit, and Live Peer Activity)
  let hoveredPeerId = null;
  let hoveredSource = null;             // 'globe' | 'orbit' | 'list' | null
  let globePeerScreen = [];             // [{peer, x, y, visible}] updated each frame
  let orbitPeerScreen = [];             // [{peer, x, y, cx, cy}] updated when orbit redraws
  let orbitPulseEls = [];               // animated SVG pulse refs on Orbit spokes
  let orbitStructureSig = '';
  let lastPeerListSig = '';

  // DOM references
  const stage = document.getElementById('stage');
  const viewGlobeEl = document.getElementById('viewGlobe');
  const viewOrbitEl = document.getElementById('viewOrbit');
  const canvas = document.getElementById('globeCanvas');
  const ctx = canvas.getContext('2d');
  const focusLayer = document.getElementById('globeFocusLayer');
  const orbitSvg = document.getElementById('orbitSvg');
  const btnGlobe = document.getElementById('btnGlobe');
  const btnOrbit = document.getElementById('btnOrbit');
  const topoTitleEl = document.getElementById('topoTitle');
  const legendEl = document.getElementById('legend');
  const btnResetView = document.getElementById('btnResetView');
  const viewNameEl = document.getElementById('viewName');
  const hudViewEl = document.getElementById('hudView');
  const hudRelayEl = document.getElementById('hudRelay');
  const hudLinksEl = document.getElementById('hudLinks');
  const legOutCount = document.getElementById('legOutCount');
  const legInCount = document.getElementById('legInCount');
  const legUnknownCount = document.getElementById('legUnknownCount');
  const warmingPill = document.getElementById('warmingPill');
  const warmingTxt = document.getElementById('warmingTxt');
  const orbitCountEl = document.getElementById('orbitCount');
  const peerPopover = document.getElementById('peerPopover');
  const ppLbl = document.getElementById('ppLbl');
  const ppRtt = document.getElementById('ppRtt');
  const ppReg = document.getElementById('ppReg');
  const ppDir = document.getElementById('ppDir');
  const ppState = document.getElementById('ppState');
  const plistEl = document.getElementById('plist');

  let stageW = 900, stageH = 540, dpr = 1;
  let canvasNeedsResize = true;

  function syncReducedMotion(){
    reducedMotion = motionQuery.matches;
    stage.dataset.reducedMotion = reducedMotion ? 'true' : 'false';
    if(reducedMotion){
      velLon = 0; velLat = 0;
    }
  }
  syncReducedMotion();
  if(motionQuery.addEventListener){
    motionQuery.addEventListener('change', syncReducedMotion);
  }

  function el(tag, attrs, parent){
    const e = document.createElementNS(NS, tag);
    if(attrs){ for(const k in attrs) e.setAttribute(k, attrs[k]); }
    if(parent) parent.appendChild(e);
    return e;
  }
  function fmtInt(n){ return (n === null || n === undefined || Number.isNaN(Number(n))) ? '—' : Number(n).toLocaleString('en-US'); }
  function fmtMs(n){ return (n === null || n === undefined || Number.isNaN(Number(n))) ? '—' : Math.round(Number(n)) + ' ms'; }
  function fmtAge(sec){
    if(sec === null || sec === undefined || Number.isNaN(Number(sec))) return '';
    if(sec < 60) return '+' + sec + 's ago';
    if(sec < 3600) return '+' + Math.floor(sec/60) + 'm ago';
    if(sec < 86400) return '+' + Math.floor(sec/3600) + 'h ago';
    return '+' + Math.floor(sec/86400) + 'd ago';
  }
  function escHtml(s){
    return String(s == null ? '' : s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  }
  function wrapLon(a){
    let x = ((a + 180) % 360 + 360) % 360 - 180;
    return x;
  }
  function angleDiff(a, b){
    return wrapLon(a - b);
  }
  function computeHomeRot(st){
    const lat = (st && st.relay && Number.isFinite(st.relay.lat)) ? st.relay.lat : 33.45;
    const lon = (st && st.relay && Number.isFinite(st.relay.lon)) ? st.relay.lon : -112.07;
    return [wrapLon(-(lon + 38)), Math.max(-50, Math.min(50, -(lat - 12))), 0];
  }
  function peerStateLabel(peer){
    const s = (peer && peer.state || 'established').toLowerCase();
    if(s === 'established' || s === 'hot' || s === 'active' || s === 'observed') return 'Connected';
    if(s === 'warm' || s === 'standby') return 'Connected';
    return 'Connected';
  }
  function dirLabel(dir){
    if(dir === 'in') return 'Incoming · they reached you';
    if(dir === 'out') return 'Outgoing · you reached them';
    return 'Direction not known yet';
  }

  // Resize observer for crisp Retina canvas
  function resizeCanvas(){
    const rect = stage.getBoundingClientRect();
    if(rect.width < 10 || rect.height < 10) return;
    stageW = rect.width;
    stageH = rect.height;
    dpr = Math.min(window.devicePixelRatio || 1, 2);
    canvas.width = Math.round(stageW * dpr);
    canvas.height = Math.round(stageH * dpr);
    canvasNeedsResize = false;
  }
  if(typeof ResizeObserver !== 'undefined'){
    new ResizeObserver(() => { canvasNeedsResize = true; }).observe(stage);
  } else {
    window.addEventListener('resize', () => { canvasNeedsResize = true; });
  }

  // ---------- Deterministic per-peer jitter (stable across /api/status polls) ----------
  // Many Cardano peers resolve to the same offline-GeoIP city centroid; a small,
  // IP/id-seeded offset fans co-located peers out across the landmass.
  function hash32(str){
    let h = 2166136261 >>> 0;
    const t = String(str || '');
    for(let i = 0; i < t.length; i++){ h ^= t.charCodeAt(i); h = Math.imul(h, 16777619); }
    return h >>> 0;
  }
  function unitRand(seed, salt){
    let x = (seed ^ Math.imul(salt + 1, 0x9e3779b1)) >>> 0;
    x ^= x >>> 16; x = Math.imul(x, 0x7feb352d);
    x ^= x >>> 15; x = Math.imul(x, 0x846ca68b);
    x ^= x >>> 16;
    return (x >>> 0) / 4294967296;
  }
  const jitterCache = new Map();
  function onLand(lon, lat){
    if(!worldLand) return false;
    if(lat < -85 || lat > 85) return false;
    return d3.geoContains(worldLand, [wrapLon(lon), lat]);
  }
  function countryAt(lon, lat){
    for(let i = 0; i < worldCountries.length; i++){
      if(d3.geoContains(worldCountries[i], [wrapLon(lon), lat])) return worldCountries[i];
    }
    return null;
  }
  function peerDisplayLL(peer){
    const base = [peer.lon, peer.lat];
    if(!worldLand) return base; // land data not loaded yet: keep original, don't cache
    const key = (peer.ip || peer.id || '') + '|' + peer.lat + '|' + peer.lon;
    const hit = jitterCache.get(key);
    if(hit) return hit;
    let out = base;
    // Only jitter peers whose GeoIP centroid itself sits on land
    if(onLand(peer.lon, peer.lat)){
      // Prefer staying inside the same country polygon as the GeoIP centroid
      const home = countryAt(peer.lon, peer.lat);
      const ok = (lon, lat) => onLand(lon, lat) && (!home || d3.geoContains(home, [wrapLon(lon), lat]));
      const seed = hash32(peer.ip || peer.id || key);
      const mag = 1.5 + unitRand(seed, 1) * 1.5;      // 1.5° – 3.0°
      const ang = unitRand(seed, 2) * Math.PI * 2;
      const cosLat = Math.max(0.25, Math.cos(peer.lat * Math.PI / 180));
      const scales = [1, 0.82, 0.66, 0.5];
      const turns = [0, 137.5, 72, 205, 291];           // deterministic angle retries (deg)
      let found = false;
      for(let si = 0; si < scales.length && !found; si++){
        for(let ti = 0; ti < turns.length && !found; ti++){
          const a = ang + turns[ti] * Math.PI / 180;
          const d = mag * scales[si];
          const lat = peer.lat + Math.sin(a) * d;
          const lon = wrapLon(peer.lon + Math.cos(a) * d / cosLat);
          if(ok(lon, lat)){ out = [lon, lat]; found = true; }
        }
      }
    }
    jitterCache.set(key, out);
    return out;
  }

  // Precompute Fibonacci-like spherical land dots once from countries-110m.json
  async function loadWorld(){
    try {
      const resp = await fetch('/vendor/countries-110m.json');
      if(!resp.ok) return;
      const world = await resp.json();
      worldLand = topojson.feature(world, world.objects.land);
      try { worldCountries = topojson.feature(world, world.objects.countries).features || []; } catch(_e){ worldCountries = []; }
      const pts = [];
      const N = 24600; // v0.1.2 refinement: ~3x denser, evenly spaced Fibonacci land grid
      const ga = Math.PI * (3 - Math.sqrt(5));
      for(let i = 0; i < N; i++){
        const y = 1 - (i / (N - 1)) * 2;
        const r = Math.sqrt(Math.max(0, 1 - y * y));
        const theta = ga * i;
        const lon = Math.atan2(Math.sin(theta) * r, Math.cos(theta) * r) * 180 / Math.PI;
        const lat = Math.asin(y) * 180 / Math.PI;
        if(d3.geoContains(worldLand, [lon, lat])){
          pts.push([lon, lat]);
        }
      }
      landDots = pts;
      jitterCache.clear();
    } catch(_e){}
  }

  function setView(v){
    currentView = v === 'orbit' ? 'orbit' : 'globe';
    stage.dataset.view = currentView;
    if(btnGlobe){
      btnGlobe.classList.toggle('on', currentView === 'globe');
      btnGlobe.setAttribute('aria-selected', String(currentView === 'globe'));
    }
    if(btnOrbit){
      btnOrbit.classList.toggle('on', currentView === 'orbit');
      btnOrbit.setAttribute('aria-selected', String(currentView === 'orbit'));
    }
    stage.classList.toggle('draggable', currentView === 'globe');
    if(legendEl) legendEl.classList.remove('bf-hidden');
    viewGlobeEl.classList.toggle('active', currentView === 'globe');
    viewOrbitEl.classList.toggle('active', currentView === 'orbit');
    if(topoTitleEl) topoTitleEl.textContent = currentView === 'orbit' ? 'P2P Orbit' : 'Globe';
    if(viewNameEl) viewNameEl.textContent = currentView === 'globe' ? 'Globe' : 'P2P Orbit';
    updateHUD(latestStatus);
    updateResetVisibility();
    if(currentView === 'orbit'){
      buildOrbitIfNeeded(latestStatus, true);
    }
    updatePopover();
  }

  function isAwayFromHome(){
    return Math.abs(angleDiff(globeRot[0], homeRot[0])) > 3.5 || Math.abs(globeRot[1] - homeRot[1]) > 2.5;
  }
  function updateResetVisibility(){
    const show = currentView === 'globe' && (userMovedGlobe && isAwayFromHome());
    btnResetView.classList.toggle('visible', show);
  }

  btnResetView.addEventListener('click', e => {
    e.stopPropagation();
    velLon = 0; velLat = 0;
    userMovedGlobe = false;
    if(reducedMotion){
      globeRot = homeRot.slice();
      resetTween = null;
      updateResetVisibility();
      return;
    }
    resetTween = {
      fromLon: globeRot[0],
      fromLat: globeRot[1],
      dLon: angleDiff(homeRot[0], globeRot[0]),
      dLat: homeRot[1] - globeRot[1],
      start: performance.now(),
      dur: RESET_TWEEN_MS
    };
    resumeAt = performance.now() + RESET_TWEEN_MS + 1200;
    updateResetVisibility();
  });

  // Pointer & touch drag with light inertia
  stage.addEventListener('pointerdown', e => {
    if(currentView !== 'globe') return;
    if(e.target && e.target.closest && e.target.closest('button')) return;
    dragging = true;
    userMovedGlobe = true;
    resetTween = null;
    velLon = 0; velLat = 0;
    dragLast = [e.clientX, e.clientY];
    dragLastTime = performance.now();
    stage.classList.add('dragging');
    if(stage.setPointerCapture) stage.setPointerCapture(e.pointerId);
  });

  stage.addEventListener('pointermove', e => {
    if(currentView !== 'globe') return;
    if(dragging){
      const now = performance.now();
      const dt = Math.max(0.004, Math.min(0.06, (now - dragLastTime) / 1000));
      const dx = e.clientX - dragLast[0];
      const dy = e.clientY - dragLast[1];
      const dLon = dx * 0.34;
      const dLat = -dy * 0.34;
      globeRot[0] = wrapLon(globeRot[0] + dLon);
      globeRot[1] = Math.max(-62, Math.min(62, globeRot[1] + dLat));
      // EMA-smoothed angular velocity for gentle inertia
      const instVLon = Math.max(-180, Math.min(180, dLon / dt));
      const instVLat = Math.max(-120, Math.min(120, dLat / dt));
      velLon = velLon * 0.55 + instVLon * 0.45;
      velLat = velLat * 0.55 + instVLat * 0.45;
      dragLast = [e.clientX, e.clientY];
      dragLastTime = now;
      updateResetVisibility();
      return;
    }
    // Hit-test visible peer dots on globe for hover detail
    const rect = stage.getBoundingClientRect();
    const mx = e.clientX - rect.left;
    const my = e.clientY - rect.top;
    let best = null, bestD = 18;
    for(let i = 0; i < globePeerScreen.length; i++){
      const p = globePeerScreen[i];
      if(!p.visible) continue;
      const d = Math.hypot(mx - p.x, my - p.y);
      if(d < bestD){ bestD = d; best = p.peer; }
    }
    if(best){
      setHoveredPeer(best.id, 'globe');
    } else if(hoveredSource === 'globe'){
      setHoveredPeer(null, null);
    }
  });

  function endDrag(){
    if(!dragging) return;
    dragging = false;
    stage.classList.remove('dragging');
    const now = performance.now();
    // If pointer rested before release, zero residual velocity
    if(now - dragLastTime > 70 || reducedMotion){
      velLon = 0; velLat = 0;
    } else {
      velLon *= 0.65;
      velLat *= 0.65;
    }
    resumeAt = now + RESUME_PAUSE_MS;
    updateResetVisibility();
  }
  stage.addEventListener('pointerup', endDrag);
  stage.addEventListener('pointercancel', endDrag);
  stage.addEventListener('pointerleave', () => {
    if(hoveredSource === 'globe') setHoveredPeer(null, null);
  });

  function setHoveredPeer(peerId, source){
    if(hoveredPeerId === peerId && hoveredSource === source) return;
    hoveredPeerId = peerId;
    hoveredSource = source;
    if(plistEl){
      const rows = plistEl.querySelectorAll('.prow.item');
      for(let i = 0; i < rows.length; i++){
        rows[i].classList.toggle('active', rows[i].dataset.peerId === peerId);
      }
    }
    // Sync Orbit spoke highlight
    if(currentView === 'orbit'){
      syncOrbitHighlight();
    }
    updatePopover();
  }

  function updatePopover(){
    if(!hoveredPeerId || !latestStatus || !Array.isArray(latestStatus.peerList)){
      peerPopover.classList.remove('visible');
      return;
    }
    let rec = null;
    if(currentView === 'globe'){
      rec = globePeerScreen.find(p => p.peer.id === hoveredPeerId && p.visible);
    } else {
      rec = orbitPeerScreen.find(p => p.peer.id === hoveredPeerId);
    }
    if(!rec){
      // Peer might be on the far side of the globe; still show info in corner if hovered from list
      if(hoveredSource === 'list'){
        const p = latestStatus.peerList.find(x => x.id === hoveredPeerId);
        if(!p){ peerPopover.classList.remove('visible'); return; }
        rec = {peer: p, x: stageW - 140, y: stageH - 96};
      } else {
        peerPopover.classList.remove('visible');
        return;
      }
    }
    const peer = rec.peer;
    const isIn = peer.direction === 'in';
    const isOut = peer.direction === 'out';
    ppLbl.textContent = peer.label || peer.ip || 'Peer';
    ppRtt.textContent = fmtMs(peer.rttMs);
    ppReg.textContent = peer.region || 'Location unknown';
    ppDir.className = 'pp-dir ' + (isIn ? 'in' : (isOut ? 'out' : 'unk'));
    ppDir.textContent = dirLabel(peer.direction);
    ppState.innerHTML = '<i></i>' + escHtml(peerStateLabel(peer));

    // Clamp cleanly inside stage bounds (14px margin on all sides)
    const popW = 276, popH = 92, pad = 14;
    let px = rec.x + 16;
    let py = rec.y - popH - 12;
    if(px + popW + pad > stageW) px = rec.x - popW - 16;
    if(px < pad) px = pad;
    if(py < pad) py = rec.y + 18;
    if(py + popH + pad > stageH) py = stageH - popH - pad;
    peerPopover.style.left = Math.round(px) + 'px';
    peerPopover.style.top = Math.round(py) + 'px';
    peerPopover.classList.add('visible');
  }

  function updateHUD(st){
    const region = (st && st.relay && st.relay.region) ? st.relay.region : 'Your relay';
    const peers = (st && Array.isArray(st.peerList)) ? st.peerList : [];
    const outCnt = (st && st.socketOutbound != null) ? st.socketOutbound : peers.filter(p => p.direction === 'out').length;
    const inCnt = (st && st.socketInbound != null) ? st.socketInbound : peers.filter(p => p.direction === 'in').length;
    const unkCnt = peers.filter(p => p.direction !== 'in' && p.direction !== 'out').length;

    if(hudViewEl) hudViewEl.textContent = currentView === 'globe' ? 'Drag to rotate' : 'Peers by latency';
    if(hudRelayEl) hudRelayEl.textContent = region;
    if(hudLinksEl) hudLinksEl.textContent = outCnt + ' outgoing · ' + inCnt + ' incoming';
    if(legOutCount) legOutCount.textContent = String(outCnt);
    if(legInCount) legInCount.textContent = String(inCnt);
    if(legUnknownCount) legUnknownCount.textContent = String(unkCnt);
    if(orbitCountEl){
      const n = peers.length;
      orbitCountEl.textContent = n === 1 ? '1 connected peer' : (n + ' connected peers');
    }

    const isWarming = Boolean(st) && peers.length === 0;
    if(isWarming && warmingTxt){
      const state = st ? st.state : 'bootstrapping';
      if(state === 'bootstrapping'){
        warmingTxt.textContent = 'Starting up · waiting for the first peers…';
      } else if(state === 'unreachable'){
        warmingTxt.textContent = 'The node is not accepting connections yet…';
      } else if(state === 'waiting' || state === 'starting'){
        warmingTxt.textContent = 'Waiting for the node · your relay pin is live…';
      } else {
        warmingTxt.textContent = 'Waiting for peers to connect…';
      }
    }
    if(warmingPill) warmingPill.classList.toggle('visible', isWarming);
  }

  // ---------- 60fps Canvas Sovereign Earth Globe ----------
  function drawGlobeFrame(nowMs){
    if(canvasNeedsResize) resizeCanvas();
    const W = stageW, H = stageH;
    if(W < 10 || H < 10) return;

    ctx.save();
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, W, H);

    const isCompact = W < 520;
    const cx = isCompact ? W * 0.50 : W * 0.53;
    const cy = isCompact ? H * 0.58 : H * 0.51;
    const R = isCompact ? Math.max(104, Math.min(W * 0.39, H * 0.37)) : Math.max(115, Math.min(W * 0.42, H * 0.445));

    const proj = d3.geoOrthographic()
      .rotate(globeRot)
      .translate([cx, cy])
      .scale(R)
      .clipAngle(90)
      .precision(0.4);
    const pathGen = d3.geoPath(proj, ctx);
    const center = [-globeRot[0], -globeRot[1]];
    const isVis = ll => d3.geoDistance(ll, center) < Math.PI / 2 - 0.015;

    // 1. Subtle atmospheric rim halo
    const atmo = ctx.createRadialGradient(cx, cy, R * 0.86, cx, cy, R + 18);
    atmo.addColorStop(0, 'rgba(247,247,245,0)');
    atmo.addColorStop(0.55, 'rgba(247,247,245,0.075)');
    atmo.addColorStop(1, 'rgba(247,247,245,0)');
    ctx.fillStyle = atmo;
    ctx.beginPath();
    ctx.arc(cx, cy, R + 18, 0, Math.PI * 2);
    ctx.fill();

    // 2. Ocean sphere
    const ocean = ctx.createRadialGradient(cx - R * 0.24, cy - R * 0.34, R * 0.05, cx, cy, R * 1.15);
    ocean.addColorStop(0, '#16161B');
    ocean.addColorStop(0.6, '#0E0E12');
    ocean.addColorStop(1, '#0B0B0D');
    ctx.fillStyle = ocean;
    ctx.beginPath();
    ctx.arc(cx, cy, R, 0, Math.PI * 2);
    ctx.fill();
    ctx.strokeStyle = '#2E2E35';
    ctx.lineWidth = 1.15;
    ctx.stroke();

    // Clip interior of sphere for graticule, land dots, and sphere shading
    ctx.save();
    ctx.beginPath();
    ctx.arc(cx, cy, R - 0.6, 0, Math.PI * 2);
    ctx.clip();

    // 3. Crisp 15-degree graticule
    ctx.beginPath();
    pathGen(graticuleGeo);
    ctx.strokeStyle = '#232329';
    ctx.lineWidth = 0.8;
    ctx.stroke();

    // 4. Dotted Sovereign Earth continents
    if(landDots.length > 0){
      ctx.fillStyle = 'rgba(247,247,245,0.30)';
      ctx.beginPath();
      // Crisp micro-dots (~0.92 CSS px) keep the 3x denser grid architectural, not muddy
      const dotR = Math.max(0.78, Math.min(0.98, R / 275));
      for(let i = 0; i < landDots.length; i++){
        const ll = landDots[i];
        if(!isVis(ll)) continue;
        const p = proj(ll);
        if(!p) continue;
        ctx.moveTo(p[0] + dotR, p[1]);
        ctx.arc(p[0], p[1], dotR, 0, Math.PI * 2);
      }
      ctx.fill();
    }

    // 5. Subtle coastline stroke
    if(worldLand){
      ctx.beginPath();
      pathGen(worldLand);
      ctx.strokeStyle = 'rgba(247,247,245,0.19)';
      ctx.lineWidth = 0.85;
      ctx.stroke();
    }

    // 6. Subtle 3D terminator shading
    const shade = ctx.createRadialGradient(cx - R * 0.28, cy - R * 0.36, R * 0.1, cx, cy, R * 1.1);
    shade.addColorStop(0, 'rgba(255,255,255,0.032)');
    shade.addColorStop(0.65, 'rgba(0,0,0,0)');
    shade.addColorStop(1, 'rgba(0,0,0,0.52)');
    ctx.fillStyle = shade;
    ctx.fillRect(cx - R, cy - R, R * 2, R * 2);
    ctx.restore();

    // 7. Directional Peer-Flow Great-Circle Arcs + Traveling Comet Pulses
    const st = latestStatus;
    const relayLat = (st && st.relay && Number.isFinite(st.relay.lat)) ? st.relay.lat : 33.45;
    const relayLon = (st && st.relay && Number.isFinite(st.relay.lon)) ? st.relay.lon : -112.07;
    const relayLL = [relayLon, relayLat];
    const peers = (st && Array.isArray(st.peerList)) ? st.peerList : [];
    const mapped = peers.filter(p => p.mapped && Number.isFinite(p.lat) && Number.isFinite(p.lon));

    const tSec = nowMs * 0.001;
    const nextScreen = [];

    for(let i = 0; i < mapped.length; i++){
      const peer = mapped[i];
      const peerLL = peerDisplayLL(peer);
      const isIn = peer.direction === 'in';
      const isOut = peer.direction === 'out';
      const isHov = hoveredPeerId === peer.id;
      const anyHov = hoveredPeerId !== null;

      // Connection direction: incoming travels peer -> relay (they reached
      // you); outgoing travels relay -> peer (you reached them). Unknown is
      // muted gray, without claiming inbound or outbound.
      const startLL = isIn ? peerLL : relayLL;
      const endLL = isIn ? relayLL : peerLL;
      const interp = d3.geoInterpolate(startLL, endLL);
      const distRad = d3.geoDistance(startLL, endLL);

      // Sample arc points with slight elevation lift near midpoint for crisp 3D depth
      const STEPS = 36;
      const liftMax = Math.min(26, 7 + distRad * 13);
      const pts = [];
      for(let s = 0; s <= STEPS; s++){
        const u = s / STEPS;
        const ll = interp(u);
        const vis = isVis(ll);
        if(!vis){ pts.push(null); continue; }
        const p = proj(ll);
        if(!p){ pts.push(null); continue; }
        const lift = Math.sin(u * Math.PI) * liftMax;
        const vx = p[0] - cx, vy = p[1] - cy;
        const len = Math.hypot(vx, vy) || 1;
        pts.push([p[0] + (vx / len) * lift, p[1] + (vy / len) * lift]);
      }

      // Draw arc polyline
      const baseAlpha = anyHov ? (isHov ? 0.96 : 0.22) : (isOut ? 0.72 : 0.56);
      ctx.save();
      ctx.beginPath();
      let started = false;
      for(let s = 0; s <= STEPS; s++){
        if(!pts[s]){ started = false; continue; }
        if(!started){ ctx.moveTo(pts[s][0], pts[s][1]); started = true; }
        else ctx.lineTo(pts[s][0], pts[s][1]);
      }
      if(isIn){
        ctx.strokeStyle = 'rgba(255,77,46,' + baseAlpha.toFixed(2) + ')';
        ctx.lineWidth = isHov ? 2.3 : 1.35;
        ctx.setLineDash([]);
      } else if(!isOut){
        ctx.strokeStyle = 'rgba(161,161,170,' + (baseAlpha * 0.55).toFixed(2) + ')';
        ctx.lineWidth = isHov ? 1.8 : 1.05;
        ctx.setLineDash([2, 5]);
      } else {
        ctx.strokeStyle = 'rgba(247,247,245,' + baseAlpha.toFixed(2) + ')';
        ctx.lineWidth = isHov ? 2.2 : 1.35;
        ctx.setLineDash([5, 4]);
        ctx.lineDashOffset = reducedMotion ? 0 : -(tSec * 16);
      }
      ctx.stroke();
      ctx.setLineDash([]);

      // Subtle directional chevron at midpoint (always visible, especially clear in reduced-motion)
      const midIdx = Math.floor(STEPS * 0.54);
      if(pts[midIdx - 1] && pts[midIdx + 1]){
        const pA = pts[midIdx - 1], pB = pts[midIdx + 1];
        const ang = Math.atan2(pB[1] - pA[1], pB[0] - pA[0]);
        const mx = pts[midIdx][0], my = pts[midIdx][1];
        const sz = isHov ? 5.2 : 4.0;
        ctx.translate(mx, my);
        ctx.rotate(ang);
        ctx.beginPath();
        ctx.moveTo(sz, 0);
        ctx.lineTo(-sz * 0.8, -sz * 0.65);
        ctx.lineTo(-sz * 0.45, 0);
        ctx.lineTo(-sz * 0.8, sz * 0.65);
        ctx.closePath();
        ctx.fillStyle = isIn
          ? 'rgba(255,120,94,' + Math.min(1, baseAlpha + 0.2).toFixed(2) + ')'
          : (!isOut
            ? 'rgba(161,161,170,' + Math.min(1, baseAlpha + 0.1).toFixed(2) + ')'
            : 'rgba(247,247,245,' + Math.min(1, baseAlpha + 0.15).toFixed(2) + ')');
        ctx.fill();
      }
      ctx.restore();

      // Traveling directional comet pulses along the arc (paused under prefers-reduced-motion)
      if(!reducedMotion){
        const speed = isIn ? 0.24 : 0.21;
        const phaseOffset = (i * 0.31) % 1;
        const pulses = isHov ? 2 : 1;
        for(let k = 0; k < pulses; k++){
          const headU = (tSec * speed + phaseOffset + k * 0.5) % 1;
          const headF = headU * STEPS;
          const idx = Math.floor(headF);
          const frac = headF - idx;
          if(idx < 0 || idx >= STEPS || !pts[idx] || !pts[idx + 1]) continue;
          const hx = pts[idx][0] + (pts[idx + 1][0] - pts[idx][0]) * frac;
          const hy = pts[idx][1] + (pts[idx + 1][1] - pts[idx][1]) * frac;

          // Short glowing tail behind head
          const tailSteps = 4;
          for(let ts = 1; ts <= tailSteps; ts++){
            const ti = idx - ts;
            if(ti < 0 || !pts[ti]) break;
            const alpha = (1 - ts / (tailSteps + 1)) * (anyHov && !isHov ? 0.25 : 0.72);
            ctx.beginPath();
            ctx.arc(pts[ti][0], pts[ti][1], Math.max(1, (isHov ? 2.6 : 2.0) * (1 - ts / (tailSteps + 1))), 0, Math.PI * 2);
            ctx.fillStyle = isIn ? 'rgba(255,77,46,' + alpha.toFixed(2) + ')' : (!isOut ? 'rgba(161,161,170,' + alpha.toFixed(2) + ')' : 'rgba(247,247,245,' + alpha.toFixed(2) + ')');
            ctx.fill();
          }

          // Bright leading comet head
          const hAlpha = anyHov && !isHov ? 0.35 : 0.98;
          ctx.beginPath();
          ctx.arc(hx, hy, isHov ? 6.5 : 5.0, 0, Math.PI * 2);
          ctx.fillStyle = isIn ? 'rgba(255,77,46,' + (hAlpha * 0.28).toFixed(2) + ')' : (!isOut ? 'rgba(161,161,170,' + (hAlpha * 0.22).toFixed(2) + ')' : 'rgba(247,247,245,' + (hAlpha * 0.22).toFixed(2) + ')');
          ctx.fill();

          ctx.beginPath();
          ctx.arc(hx, hy, isHov ? 3.1 : 2.4, 0, Math.PI * 2);
          ctx.fillStyle = isIn ? 'rgba(255,232,224,' + hAlpha.toFixed(2) + ')' : (!isOut ? 'rgba(228,228,231,' + hAlpha.toFixed(2) + ')' : 'rgba(255,255,255,' + hAlpha.toFixed(2) + ')');
          ctx.fill();
        }
      }

      // Peer endpoint dot
      const pVis = isVis(peerLL);
      const pp = pVis ? proj(peerLL) : null;
      if(pp){
        nextScreen.push({peer, x: pp[0], y: pp[1], visible: true});
        const dotAlpha = anyHov ? (isHov ? 1 : 0.32) : 0.95;
        ctx.save();
        ctx.globalAlpha = dotAlpha;
        if(isIn){
          // Incoming: solid Vermilion beacon + soft halo
          ctx.beginPath();
          ctx.arc(pp[0], pp[1], isHov ? 10 : 7, 0, Math.PI * 2);
          ctx.fillStyle = 'rgba(255,77,46,0.22)';
          ctx.fill();
          ctx.beginPath();
          ctx.arc(pp[0], pp[1], isHov ? 4.6 : 3.5, 0, Math.PI * 2);
          ctx.fillStyle = VERM;
          ctx.fill();
          if(isHov){
            ctx.strokeStyle = '#FFF1EC';
            ctx.lineWidth = 1.3;
            ctx.stroke();
          }
        } else if(!isOut){
          // Unknown direction: muted gray, no inbound/outbound claim
          ctx.beginPath();
          ctx.arc(pp[0], pp[1], isHov ? 8 : 5.6, 0, Math.PI * 2);
          ctx.fillStyle = 'rgba(161,161,170,0.16)';
          ctx.fill();
          ctx.beginPath();
          ctx.arc(pp[0], pp[1], isHov ? 3.6 : 2.8, 0, Math.PI * 2);
          ctx.fillStyle = GRAY;
          ctx.fill();
        } else {
          // Outgoing: crisp Alabaster hollow ring + subtle halo
          ctx.beginPath();
          ctx.arc(pp[0], pp[1], isHov ? 9.5 : 6.8, 0, Math.PI * 2);
          ctx.fillStyle = 'rgba(247,247,245,0.16)';
          ctx.fill();
          ctx.beginPath();
          ctx.arc(pp[0], pp[1], isHov ? 4.8 : 3.7, 0, Math.PI * 2);
          ctx.fillStyle = '#0B0B0D';
          ctx.fill();
          ctx.strokeStyle = ALA;
          ctx.lineWidth = isHov ? 2.1 : 1.7;
          ctx.stroke();
        }
        ctx.restore();
      }
    }

    globePeerScreen = nextScreen;
    syncGlobeFocusTargets(nextScreen);

    // 8. User's Relay Beacon (calm breathing pulse + clean pill tag)
    if(isVis(relayLL)){
      const rp = proj(relayLL);
      if(rp){
        const pulsing = nowMs < blockPulseUntil;
        const breathe = reducedMotion ? 0.5 : (0.5 + 0.5 * Math.sin(tSec * (peers.length === 0 ? 2.4 : 1.8)));
        const outerR = (pulsing ? 26 : (peers.length === 0 ? 22 : 16)) + breathe * 6;

        ctx.beginPath();
        ctx.arc(rp[0], rp[1], outerR, 0, Math.PI * 2);
        ctx.fillStyle = 'rgba(255,77,46,' + ((pulsing ? 0.24 : 0.14) * (1 - breathe * 0.45)).toFixed(3) + ')';
        ctx.fill();

        ctx.beginPath();
        ctx.arc(rp[0], rp[1], 10 + breathe * 2, 0, Math.PI * 2);
        ctx.fillStyle = 'rgba(255,77,46,0.26)';
        ctx.fill();

        ctx.beginPath();
        ctx.arc(rp[0], rp[1], 5.6, 0, Math.PI * 2);
        ctx.fillStyle = VERM;
        ctx.fill();

        ctx.beginPath();
        ctx.arc(rp[0], rp[1], 2.3, 0, Math.PI * 2);
        ctx.fillStyle = '#FFF1EC';
        ctx.fill();

        // Clean single home relay pill tag (never cluttered by peer callouts)
        const relayTag = (st && st.relay && st.relay.label) ? st.relay.label : 'YOUR RELAY · PHX';
        ctx.font = '600 10.5px "Geist Mono", monospace';
        const tw = ctx.measureText(relayTag).width;
        const bw = tw + 18, bh = 22;
        let bx = rp[0] - bw - 14;
        if(bx < 14) bx = rp[0] + 14;
        let by = rp[1] - bh / 2;
        by = Math.max(14, Math.min(H - bh - 14, by));

        ctx.fillStyle = VERM;
        roundRect(ctx, bx, by, bw, bh, 6);
        ctx.fill();
        ctx.fillStyle = '#0B0B0D';
        ctx.textAlign = 'center';
        ctx.textBaseline = 'middle';
        ctx.fillText(relayTag, bx + bw / 2, by + bh / 2 + 0.5);
      }
    }

    ctx.restore();

    // Keep popover anchored to moving peer while globe rotates
    if(hoveredPeerId && currentView === 'globe'){
      updatePopover();
    }
  }

  function roundRect(c, x, y, w, h, r){
    c.beginPath();
    c.moveTo(x + r, y);
    c.lineTo(x + w - r, y);
    c.quadraticCurveTo(x + w, y, x + w, y + r);
    c.lineTo(x + w, y + h - r);
    c.quadraticCurveTo(x + w, y + h, x + w - r, y + h);
    c.lineTo(x + r, y + h);
    c.quadraticCurveTo(x, y + h, x, y + h - r);
    c.lineTo(x, y + r);
    c.quadraticCurveTo(x, y, x + r, y);
    c.closePath();
  }

  // Maintain lightweight keyboard-focusable hit buttons over visible globe peers (no DOM churn)
  const focusBtnMap = new Map();
  function syncGlobeFocusTargets(visiblePeers){
    const seen = new Set();
    for(let i = 0; i < visiblePeers.length; i++){
      const {peer, x, y} = visiblePeers[i];
      seen.add(peer.id);
      let btn = focusBtnMap.get(peer.id);
      if(!btn){
        btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'peer-hit';
        btn.dataset.peerId = peer.id;
        btn.setAttribute('aria-label', (peer.label || peer.ip) + ' ' + (peer.region || '') + ' ' + dirLabel(peer.direction) + ' ' + fmtMs(peer.rttMs));
        btn.addEventListener('focus', () => setHoveredPeer(peer.id, 'globe'));
        btn.addEventListener('blur', () => { if(hoveredPeerId === peer.id && hoveredSource === 'globe') setHoveredPeer(null, null); });
        btn.addEventListener('mouseenter', () => setHoveredPeer(peer.id, 'globe'));
        btn.addEventListener('mouseleave', () => { if(hoveredPeerId === peer.id && hoveredSource === 'globe') setHoveredPeer(null, null); });
        focusLayer.appendChild(btn);
        focusBtnMap.set(peer.id, btn);
      }
      btn.style.transform = 'translate(' + Math.round(x) + 'px,' + Math.round(y) + 'px)';
      btn.style.display = '';
    }
    for(const [id, btn] of focusBtnMap.entries()){
      if(!seen.has(id)){
        btn.style.display = 'none';
      }
    }
  }

  // ---------- P2P Orbit Radar (with matching directional flow) ----------
  function buildOrbitIfNeeded(st, force){
    const peers = (st && Array.isArray(st.peerList)) ? st.peerList : [];
    const hot = peers.length;
    const warm = 0;
    const cold = 0;
    const block = st && st.tip && st.tip.height != null ? st.tip.height : '';
    const delay = '';
    const relayLbl = st && st.relay && st.relay.label ? st.relay.label : 'YOUR RELAY';
    const sig = JSON.stringify([hot, warm, cold, block, delay, relayLbl, peers.slice(0, 18).map(p => [p.id, p.direction, Math.round(p.rttMs || 0)])]);
    if(!force && sig === orbitStructureSig) return;
    orbitStructureSig = sig;

    const W = 1040, H = 580;
    const cx = 540, cy = 294;
    const rHotIn = 78, rHotOut = 182, rWarm = 224, rCold = 264;
    orbitSvg.innerHTML = '';
    orbitPulseEls = [];
    orbitPeerScreen = [];

    const defs = el('defs', {}, orbitSvg);
    defs.innerHTML =
      '<radialGradient id="orbCore" cx="50%" cy="50%" r="50%"><stop offset="0%" stop-color="rgba(255,77,46,0.14)"/><stop offset="100%" stop-color="rgba(255,77,46,0)"/></radialGradient>' +
      '<filter id="orbGlow" x="-200%" y="-200%" width="500%" height="500%"><feGaussianBlur stdDeviation="3.5" result="b"/><feMerge><feMergeNode in="b"/><feMergeNode in="SourceGraphic"/></feMerge></filter>';

    el('circle', {cx, cy, r: rHotOut + 8, fill: 'url(#orbCore)'}, orbitSvg);

    const gC = el('g', {}, orbitSvg);
    el('line', {x1: cx - rCold - 16, y1: cy, x2: cx + rCold + 16, y2: cy, stroke: '#25252A', 'stroke-width': 1}, gC);
    el('line', {x1: cx, y1: cy - rCold - 16, x2: cx, y2: cy + rCold + 16, stroke: '#25252A', 'stroke-width': 1}, gC);
    el('line', {x1: cx - rCold * 0.72, y1: cy - rCold * 0.72, x2: cx + rCold * 0.72, y2: cy + rCold * 0.72, stroke: '#1C1C20', 'stroke-width': 1, 'stroke-dasharray': '2 6'}, gC);
    el('line', {x1: cx - rCold * 0.72, y1: cy + rCold * 0.72, x2: cx + rCold * 0.72, y2: cy - rCold * 0.72, stroke: '#1C1C20', 'stroke-width': 1, 'stroke-dasharray': '2 6'}, gC);
    for(let a = 0; a < 360; a += 5){
      const rad = (a - 90) * Math.PI / 180, L = (a % 30 === 0) ? 9 : 4;
      el('line', {
        x1: cx + Math.cos(rad) * (rCold + 6), y1: cy + Math.sin(rad) * (rCold + 6),
        x2: cx + Math.cos(rad) * (rCold + 6 + L), y2: cy + Math.sin(rad) * (rCold + 6 + L),
        stroke: a % 30 === 0 ? '#3F3F46' : '#25252A', 'stroke-width': 1
      }, gC);
    }

    // Concentric rings
    el('circle', {cx, cy, r: rHotIn, fill: 'none', stroke: '#2A2A2F', 'stroke-width': 1, 'stroke-dasharray': '1 4'}, orbitSvg);
    el('circle', {cx, cy, r: rHotOut, fill: 'none', stroke: 'rgba(255,77,46,.42)', 'stroke-width': 1.2}, orbitSvg);
    el('circle', {cx, cy, r: rWarm, fill: 'none', stroke: '#36363D', 'stroke-width': 1}, orbitSvg);
    el('circle', {cx, cy, r: rCold, fill: 'none', stroke: '#26262C', 'stroke-width': 1, 'stroke-dasharray': '3 5'}, orbitSvg);

    const pol = (r, deg) => {
      const a = (deg - 90) * Math.PI / 180;
      return [cx + r * Math.cos(a), cy + r * Math.sin(a)];
    };

    const warmN = Math.min(40, warm || 0);
    const coldN = Math.min(60, cold || 0);
    for(let i = 0; i < warmN; i++){
      const p = pol(rWarm, (i / warmN) * 360 + 7);
      el('circle', {cx: p[0], cy: p[1], r: 3.0, fill: ALA, 'fill-opacity': 0.30}, orbitSvg);
    }
    for(let i = 0; i < coldN; i++){
      const p = pol(rCold, (i / coldN) * 360 + 3);
      el('circle', {cx: p[0], cy: p[1], r: 2.2, fill: GRAY, 'fill-opacity': 0.30}, orbitSvg);
    }

    if(orbitCountEl){
      const n = peers.length;
      orbitCountEl.textContent = n === 1 ? '1 connected peer' : (n + ' connected peers');
    }

    const plotPeers = peers.slice(0, 18);
    const rttVals = plotPeers.map(p => p.rttMs).filter(v => v !== null && v !== undefined);
    const minRtt = rttVals.length ? Math.min(15, ...rttVals) : 15;
    const maxRtt = rttVals.length ? Math.max(140, ...rttVals) : 140;
    const rttR = ms => {
      const v = (ms === null || ms === undefined) ? (minRtt + maxRtt) / 2 : ms;
      const frac = (Math.max(minRtt, Math.min(maxRtt, v)) - minRtt) / Math.max(1, maxRtt - minRtt);
      return rHotIn + frac * (rHotOut - rHotIn - 10);
    };

    const gSpokes = el('g', {}, orbitSvg);
    const gPulses = el('g', {}, orbitSvg);
    const gNodes = el('g', {}, orbitSvg);

    const peerNodes = plotPeers.map((peer, idx) => {
      const span = 304;
      const deg = plotPeers.length === 1 ? 65 : 28 + (idx / Math.max(1, plotPeers.length - 1)) * span;
      const r = rttR(peer.rttMs);
      const pos = pol(r, deg);
      return {peer, deg, r, pos};
    });

    peerNodes.forEach(({peer, deg, r, pos}, idx) => {
      const isIn = peer.direction === 'in';
      const isOut = peer.direction === 'out';
      const line = el('line', {
        x1: cx, y1: cy, x2: pos[0], y2: pos[1],
        stroke: isIn ? VERM : (isOut ? ALA : GRAY),
        'stroke-width': isOut ? 1.4 : 1.25,
        'stroke-opacity': isOut ? 0.78 : 0.58,
        'stroke-dasharray': isOut ? '5 4' : (isIn ? '' : '2 5'),
        'data-peer-id': peer.id
      }, gSpokes);

      // Mid-spoke chevron follows connection direction: incoming peer -> hub,
      // outgoing hub -> peer.
      const mx = cx + (pos[0] - cx) * 0.55;
      const my = cy + (pos[1] - cy) * 0.55;
      const ang = Math.atan2(isIn ? cy - pos[1] : pos[1] - cy, isIn ? cx - pos[0] : pos[0] - cx) * 180 / Math.PI;
      el('path', {
        d: 'M4 0L-3 -2.6L-1.5 0L-3 2.6Z',
        transform: 'translate(' + mx.toFixed(1) + ',' + my.toFixed(1) + ') rotate(' + ang.toFixed(1) + ')',
        fill: isIn ? '#FF7B63' : (isOut ? ALA : GRAY),
        'fill-opacity': isOut ? 0.85 : 0.82
      }, gSpokes);

      // Traveling pulse on spoke: incoming peer -> hub (they reached you);
      // outgoing hub -> peer (you reached them).
      const pulseDot = el('circle', {
        cx: isIn ? pos[0] : cx,
        cy: isIn ? pos[1] : cy,
        r: isIn ? 2.6 : 2.7,
        fill: isIn ? '#FFE8E0' : (isOut ? '#FFFFFF' : '#E4E4E7'),
        stroke: isIn ? VERM : (isOut ? ALA : GRAY),
        'stroke-width': 1.2,
        opacity: reducedMotion ? 0 : 0.95
      }, gPulses);
      orbitPulseEls.push({
        el: pulseDot,
        lineEl: line,
        peer,
        isIn,
        x0: isIn ? pos[0] : cx,
        y0: isIn ? pos[1] : cy,
        x1: isIn ? cx : pos[0],
        y1: isIn ? cy : pos[1],
        phase: (idx * 0.27) % 1
      });

      // Interactive peer node
      const gN = el('g', {style: 'cursor:pointer', tabindex: '0', 'data-peer-id': peer.id}, gNodes);
      el('circle', {cx: pos[0], cy: pos[1], r: 12, fill: 'transparent'}, gN);
      el('circle', {
        cx: pos[0], cy: pos[1], r: 6.5,
        fill: isIn ? VERM : (isOut ? ALA : GRAY),
        'fill-opacity': isIn ? 0.22 : 0.16
      }, gN);
      el('circle', {
        cx: pos[0], cy: pos[1], r: isOut ? 4.1 : 3.8,
        fill: isOut ? '#0B0B0D' : (isIn ? VERM : '#18181B'),
        stroke: isOut ? ALA : (isIn ? '#FFF1EC' : GRAY),
        'stroke-width': isOut ? 1.8 : 0.8,
        filter: 'url(#orbGlow)'
      }, gN);

      // Subtle compact label outside node
      const lp = pol(r + 16, peerNodes[idx].deg);
      const anchor = lp[0] < cx - 10 ? 'end' : lp[0] > cx + 10 ? 'start' : 'middle';
      const lbl = el('text', {
        x: lp[0].toFixed(1), y: (lp[1] + 3.5).toFixed(1),
        'text-anchor': anchor, 'font-size': 10, fill: isIn ? '#E4E4E7' : '#A1A1AA'
      }, gN);
      lbl.textContent = (peer.label || '').split('-')[0] + (peer.rttMs != null ? ' ' + Math.round(peer.rttMs) + 'ms' : '');

      const onEnter = () => {
        // Compute stage-relative coordinates from SVG viewBox
        const svgRect = orbitSvg.getBoundingClientRect();
        const scale = Math.min(svgRect.width / W, svgRect.height / H);
        const offX = (svgRect.width - W * scale) / 2;
        const offY = (svgRect.height - H * scale) / 2;
        const sx = offX + pos[0] * scale;
        const sy = offY + pos[1] * scale;
        const rec = orbitPeerScreen.find(o => o.peer.id === peer.id);
        if(rec){ rec.x = sx; rec.y = sy; }
        setHoveredPeer(peer.id, 'orbit');
      };
      const onLeave = () => {
        if(hoveredPeerId === peer.id && hoveredSource === 'orbit') setHoveredPeer(null, null);
      };
      gN.addEventListener('mouseenter', onEnter);
      gN.addEventListener('mouseleave', onLeave);
      gN.addEventListener('focus', onEnter);
      gN.addEventListener('blur', onLeave);

      orbitPeerScreen.push({peer, x: pos[0], y: pos[1], svgX: pos[0], svgY: pos[1]});
    });

    // Live block adoption callout
    if(peerNodes.length > 0 && block !== ''){
      const fp = peerNodes[0].pos;
      el('circle', {cx: fp[0], cy: fp[1], r: 16, fill: 'none', stroke: VERM, 'stroke-width': 1.2, 'stroke-opacity': 0.55}, orbitSvg);
      const bx = cx + 168, by = 78;
      el('path', {d: 'M' + fp[0].toFixed(1) + ',' + fp[1].toFixed(1) + ' L' + bx + ',' + by + ' L' + (bx + 26) + ',' + by, fill: 'none', stroke: VERM, 'stroke-width': 1, 'stroke-opacity': 0.7}, orbitSvg);
      const bText = 'Block #' + fmtInt(block) + (delay !== '' ? ' · +' + delay + 'ms' : '');
      const bw = bText.length * 6.8 + 26;
      el('rect', {x: bx + 26, y: by - 13, width: bw, height: 26, rx: 7, fill: '#0B0B0D', 'fill-opacity': 0.94, stroke: VERM, 'stroke-width': 1}, orbitSvg);
      el('circle', {cx: bx + 38, cy: by, r: 3.2, fill: VERM}, orbitSvg);
      const bt = el('text', {x: bx + 48, y: by + 4, 'font-size': 11, fill: ALA}, orbitSvg);
      bt.textContent = bText;
    }

    // Center Relay Hub
    el('circle', {cx, cy, r: 33, fill: '#0B0B0D', stroke: VERM, 'stroke-width': 1.8}, orbitSvg);
    el('circle', {cx, cy, r: 26, fill: 'rgba(255,77,46,.11)', stroke: 'rgba(255,77,46,.38)', 'stroke-width': 1}, orbitSvg);
    const mark = el('g', {transform: 'translate(' + (cx - 11) + ',' + (cy - 13) + ') scale(0.8)'}, orbitSvg);
    el('path', {d: 'M2 2h24v6.5H18.2V23.5H26V30H2v-6.5h7.8V8.5H2V2z', fill: VERM}, mark);

    const tagW = relayLbl.length * 6.7 + 18;
    el('rect', {x: cx - tagW / 2, y: cy - 62, width: tagW, height: 21, rx: 6, fill: VERM}, orbitSvg);
    const rt = el('text', {x: cx, y: cy - 48, 'text-anchor': 'middle', 'font-size': 10.5, 'font-weight': 600, fill: '#0B0B0D'}, orbitSvg);
    rt.textContent = relayLbl;

    syncOrbitHighlight();
  }

  function syncOrbitHighlight(){
    const anyHov = hoveredPeerId !== null;
    for(let i = 0; i < orbitPulseEls.length; i++){
      const o = orbitPulseEls[i];
      const isHov = o.peer.id === hoveredPeerId;
      const isOut = o.peer.direction === 'out';
      o.lineEl.setAttribute('stroke-opacity', anyHov ? (isHov ? '1' : '0.18') : (isOut ? '0.78' : '0.58'));
      o.lineEl.setAttribute('stroke-width', isHov ? '2.3' : (isOut ? '1.4' : '1.25'));
    }
  }

  function animateOrbitPulses(nowMs){
    const tSec = nowMs * 0.001;
    for(let i = 0; i < orbitPulseEls.length; i++){
      const o = orbitPulseEls[i];
      if(reducedMotion){
        o.el.setAttribute('opacity', '0');
        continue;
      }
      const speed = o.isIn ? 0.30 : 0.26;
      const u = (tSec * speed + o.phase) % 1;
      const x = o.x0 + (o.x1 - o.x0) * u;
      const y = o.y0 + (o.y1 - o.y0) * u;
      o.el.setAttribute('cx', x.toFixed(1));
      o.el.setAttribute('cy', y.toFixed(1));
      const fade = Math.sin(u * Math.PI);
      const anyHov = hoveredPeerId !== null;
      const isHov = o.peer.id === hoveredPeerId;
      o.el.setAttribute('opacity', ((anyHov && !isHov ? 0.25 : 0.95) * Math.min(1, fade * 2.2)).toFixed(2));
    }
  }

  // ---------- Unified 60fps Animation Loop ----------
  let lastFrameMs = performance.now();
  function tick(nowMs){
    const dt = Math.min(0.05, Math.max(0, (nowMs - lastFrameMs) / 1000));
    lastFrameMs = nowMs;

    if(currentView === 'globe'){
      if(resetTween){
        const u = Math.min(1, (nowMs - resetTween.start) / resetTween.dur);
        const ease = 1 - Math.pow(1 - u, 3); // easeOutCubic
        globeRot[0] = wrapLon(resetTween.fromLon + resetTween.dLon * ease);
        globeRot[1] = resetTween.fromLat + resetTween.dLat * ease;
        if(u >= 1){
          globeRot = homeRot.slice();
          resetTween = null;
          updateResetVisibility();
        }
      } else if(!dragging){
        // Apply light inertia after drag release
        if(!reducedMotion && (Math.abs(velLon) > 0.08 || Math.abs(velLat) > 0.08)){
          globeRot[0] = wrapLon(globeRot[0] + velLon * dt);
          globeRot[1] = Math.max(-62, Math.min(62, globeRot[1] + velLat * dt));
          const decay = Math.exp(-INERTIA_DECAY * dt);
          velLon *= decay;
          velLat *= decay;
          if(Math.abs(velLon) <= 0.08 && Math.abs(velLat) <= 0.08){
            velLon = 0; velLat = 0;
            resumeAt = nowMs + RESUME_PAUSE_MS;
          }
          updateResetVisibility();
        } else if(!reducedMotion && nowMs >= resumeAt){
          // Smoothly ease back into calm ambient rotation
          const ramp = resumeAt > 0 ? Math.min(1, (nowMs - resumeAt) / RESUME_RAMP_MS) : 1;
          globeRot[0] = wrapLon(globeRot[0] + AUTO_ROT_DEG_PER_SEC * ramp * dt);
        }
      }

      stage.dataset.rotLon = globeRot[0].toFixed(2);
      stage.dataset.rotLat = globeRot[1].toFixed(2);
      drawGlobeFrame(nowMs);
    } else {
      animateOrbitPulses(nowMs);
    }

    requestAnimationFrame(tick);
  }

  // ---------- Live Peer Activity Panel ----------
  function renderPeers(st){
    const peers = (st && Array.isArray(st.peerList)) ? st.peerList : [];
    const badge = document.getElementById('peerCountBadge');
    if(badge) badge.textContent = peers.length + (peers.length === 1 ? ' active socket' : ' active sockets');
    if(!plistEl) return;

    const sig = JSON.stringify([st && st.state, peers.map(p => [p.id, p.direction, Math.round(p.rttMs || 0), p.region])]);
    if(sig === lastPeerListSig) return;
    lastPeerListSig = sig;

    if(peers.length === 0){
      const state = st ? st.state : 'bootstrapping';
      const title = state === 'bootstrapping'
        ? 'Starting up'
        : state === 'unreachable'
        ? 'Waiting for connections'
        : 'Waiting for peers';
      const sub = state === 'bootstrapping'
        ? 'Your relay pin is already on the globe. Peer arcs appear as other nodes connect.'
        : 'These are live connections only. Nothing here is invented.';

      plistEl.innerHTML =
        '<div class="pwarm-wrap">' +
          '<div class="pwarm-note"><b>' + escHtml(title) + '</b><span>' + escHtml(sub) + '</span></div>' +
          '<div class="pwarm-row"><span class="pwarm-sk" style="width:38%"></span><span class="pwarm-sk" style="width:22%"></span><span class="pwarm-sk" style="width:16%"></span></div>' +
          '<div class="pwarm-row"><span class="pwarm-sk" style="width:46%"></span><span class="pwarm-sk" style="width:18%"></span><span class="pwarm-sk" style="width:14%"></span></div>' +
          '<div class="pwarm-row"><span class="pwarm-sk" style="width:34%"></span><span class="pwarm-sk" style="width:24%"></span><span class="pwarm-sk" style="width:16%"></span></div>' +
        '</div>';
      return;
    }

    let html = '';
    peers.forEach((p, i) => {
      const isIn = p.direction === 'in';
      const activeCls = hoveredPeerId === p.id ? ' active' : '';
      html += '<div class="prow item' + (isIn ? ' is-in' : '') + activeCls + '" data-peer-id="' + escHtml(p.id) + '" tabindex="0">' +
        '<span class="rk">' + String(i + 1).padStart(2, '0') + '</span>' +
        '<div class="nm"><b>' + escHtml(p.label || p.ip) + '</b><i>' + escHtml(p.region || 'Location unknown') + '</i></div>' +
        '<span><i class="dir ' + (isIn ? 'in' : (p.direction === 'out' ? 'out' : 'unk')) + '">' + (isIn ? 'In' : (p.direction === 'out' ? 'Out' : '—')) + '</i></span>' +
        '<span class="rtt">' + fmtMs(p.rttMs) + '</span>' +
      '</div>';
    });
    plistEl.innerHTML = html;

    // Bind row hover & focus -> highlight on Globe / Orbit
    const rows = plistEl.querySelectorAll('.prow.item');
    for(let i = 0; i < rows.length; i++){
      const row = rows[i];
      const pid = row.dataset.peerId;
      const enter = () => setHoveredPeer(pid, 'list');
      const leave = () => { if(hoveredPeerId === pid && hoveredSource === 'list') setHoveredPeer(null, null); };
      row.addEventListener('mouseenter', enter);
      row.addEventListener('mouseleave', leave);
      row.addEventListener('focus', enter);
      row.addEventListener('blur', leave);
    }
  }


  // ---------- Status Application (globe / orbit / peer list) ----------
  function applyStatus(st){
    latestStatus = st;
    const newHome = computeHomeRot(st);
    const homeChanged = Math.abs(angleDiff(newHome[0], homeRot[0])) > 0.2 || Math.abs(newHome[1] - homeRot[1]) > 0.2;
    homeRot = newHome;
    if(!hasInitializedHome){
      globeRot = homeRot.slice();
      hasInitializedHome = true;
    } else if(homeChanged && !userMovedGlobe && !dragging){
      globeRot = homeRot.slice();
    }

    const height = st && ((st.tip && st.tip.height) || (st.chain && st.chain.block));
    if(height != null && height !== lastBlockSeen){
      if(lastBlockSeen !== null) blockPulseUntil = performance.now() + 2600;
      lastBlockSeen = height;
    }

    updateHUD(st);
    renderPeers(st);
    buildOrbitIfNeeded(st, false);
  }

  function initGlobe(){
    loadWorld();
    requestAnimationFrame(tick);
  }

  window.IDEFYGlobe = {
    init: initGlobe,
    applyStatus: applyStatus,
    setView: setView,
    currentView: () => currentView
  };

})();
