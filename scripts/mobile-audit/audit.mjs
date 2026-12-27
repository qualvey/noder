#!/usr/bin/env node
/**
 * Noder 移动端 UI 审计（可复测版）。用法与口径见同目录 README.md。
 * 前提：后端已在 AUDIT_BASE 运行且已造数（run.sh 一键完成）。本脚本只读不写数据
 *（弹窗尝试均不提交表单）。退出码：存在「不合格」页面或 P0 检查失败时为 1。
 */
import { chromium } from 'playwright-core';
import fs from 'node:fs';
import path from 'node:path';

const BASE = process.env.AUDIT_BASE || 'http://127.0.0.1:8081';
const DEV_BASE = process.env.AUDIT_DEV_BASE || '';
const TOKEN = process.env.AUDIT_TOKEN || 'audit-local-token-2026';
const CHROMIUM_PATH = process.env.CHROMIUM_PATH || (fs.existsSync('/usr/bin/chromium') ? '/usr/bin/chromium' : undefined);

const args = Object.fromEntries(process.argv.slice(2).map((a) => {
  const m = a.match(/^--([^=]+)(?:=(.*))?$/);
  return m ? [m[1], m[2] ?? true] : [a, true];
}));
const ONLY = typeof args.only === 'string' ? args.only.split(',').map((s) => s.trim()) : null;
const OUT = path.resolve(process.cwd(), (typeof args.out === 'string' && args.out) || process.env.AUDIT_OUT || 'docs/mobile-ui-audit-rerun');
const VIEWPORTS = (typeof args.viewports === 'string' ? args.viewports : '390x844,360x740')
  .split(',').map((s) => { const [w, h] = s.split('x').map(Number); return { w, h }; });

const PAGES = [
  { name: 'nodes', path: '/nodes' },
  { name: 'agents', path: '/agents' },
  { name: 'users', path: '/users' },
  { name: 'files', path: '/files' },
  { name: 'templates', path: '/templates' },
  { name: 'pending', path: '/pending' },
  { name: 'release-logs', path: '/release-logs' },
  { name: 'request-logs', path: '/request-logs' },
  { name: 'webhooks', path: '/webhooks' },
  { name: 'settings', path: '/settings' },
  { name: 'help', path: '/help' },
  { name: 'tool-watermark', path: '/tools/watermark' },
  { name: 'tool-transfer', path: '/tools/transfer' },
  { name: 'tool-qrcode', path: '/tools/qrcode' },
];
// 表格横滑即判不合格的页面（操作列为关键操作）；files 的内核子表只告警
const TABLE_CRITICAL = new Set(['agents', 'users', 'pending', 'release-logs', 'request-logs']);
// 首屏必须见主创建动作的页面
const CREATE_PRIMARY = {
  nodes: /添加节点/, agents: /新增 Agent/, users: /新增用户/, files: /上传分发文件/,
};
// 390 档关键弹窗尝试（不提交）：[键名, 模式, 参数]
const MODALS = {
  nodes: [['token', 'role', /admin token/i], ['create', 'role', /添加节点/]],
  agents: [['create', 'role', /新增 Agent/]],
  users: [['create', 'role', /新增用户/]],
  files: [['create', 'role', /上传分发文件/]],
  templates: [['branch', 'dom-text', '模板分支管理']],
  'release-logs': [['detail', 'role', /详情|查看/], ['detail-row', 'dom-row', null]],
};

function measureFn() {
  const vw = innerWidth, vh = innerHeight;
  const vis = (el) => { const r = el.getBoundingClientRect(); const s = getComputedStyle(el); return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none' && +s.opacity !== 0; };
  const desc = (el) => {
    const t = (el.getAttribute('aria-label') || el.getAttribute('title') || el.innerText || el.value || '').trim().replace(/\s+/g, ' ').slice(0, 42);
    const c = (el.className && el.className.baseVal !== undefined ? el.className.baseVal : el.className || '');
    return el.tagName.toLowerCase() + '.' + String(c).split(' ').slice(0, 2).join('.') + ' "' + t + '"';
  };
  const rights = [];
  document.querySelectorAll('body *').forEach((el) => {
    if (!vis(el)) return;
    const r = el.getBoundingClientRect();
    if (r.right > vw + 2 && r.left < vw && r.width > 0 && r.width < vw * 3) rights.push({ d: desc(el), right: Math.round(r.right), w: Math.round(r.width) });
  });
  rights.sort((a, b) => b.right - a.right);
  const hContainers = [];
  document.querySelectorAll('body *').forEach((el) => {
    const s = getComputedStyle(el);
    if ((s.overflowX === 'auto' || s.overflowX === 'scroll') && el.scrollWidth > el.clientWidth + 2 && el.clientWidth > 0)
      hContainers.push({ d: desc(el), sw: el.scrollWidth, cw: el.clientWidth });
  });
  const tt = [];
  document.querySelectorAll('button,a,input,select,textarea,[role=button],summary').forEach((el) => {
    if (!vis(el)) return;
    const r = el.getBoundingClientRect();
    if (r.bottom < 0 || r.top > vh || r.right < 0 || r.left > vw) return;
    tt.push({ d: desc(el), w: Math.round(r.width), h: Math.round(r.height), min: Math.round(Math.min(r.width, r.height)) });
  });
  tt.sort((a, b) => a.min - b.min);
  const fonts = {}; let below14 = 0, below12 = 0;
  document.querySelectorAll('body *').forEach((el) => {
    const hasTxt = [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim());
    if (!hasTxt || !vis(el)) return;
    const r = el.getBoundingClientRect();
    if (r.bottom < 0 || r.top > vh) return;
    const fs = parseFloat(getComputedStyle(el).fontSize);
    const k = String(Math.round(fs));
    fonts[k] = (fonts[k] || 0) + 1;
    if (fs < 14) below14++;
    if (fs < 12) below12++;
  });
  const primary = [...document.querySelectorAll('button,a')]
    .filter((el) => vis(el) && /(新建|新增|添加|上传|导入|创建)/.test(el.innerText || ''))
    .map((el) => { const r = el.getBoundingClientRect(); return { t: (el.innerText || '').trim().slice(0, 24), inView: r.bottom > 0 && r.top < vh && r.right > 0 && r.left < vw }; });
  const hdr = document.querySelector('header') || document.querySelector('[class*=topbar]');
  const hr = hdr ? hdr.getBoundingClientRect() : null;
  return {
    vw, vh, docOverflowX: document.documentElement.scrollWidth - vw,
    rights: rights.slice(0, 6), hContainers: hContainers.slice(0, 5),
    touchTotal: tt.length, touchUnder44: tt.filter((t) => t.min < 44).length,
    touchSmallest: tt.filter((t) => t.min < 44).slice(0, 5),
    fonts, below14, below12, primary,
    header: hdr ? { pos: getComputedStyle(hdr).position, top: hr ? Math.round(hr.top) : null, h: hr ? Math.round(hr.height) : null } : null,
    scrollH: document.documentElement.scrollHeight,
  };
}

function modalMeasureFn() {
  const out = [];
  document.querySelectorAll('.modal,.modal-card,.modal-content,.modal-panel,[class*=token-modal] [class*=card],[role=dialog]').forEach((el) => {
    const ov = el.closest('.modal-overlay');
    const r = el.getBoundingClientRect();
    const s = getComputedStyle(el);
    const os = ov ? getComputedStyle(ov) : s;
    if (r.width > 200 && s.display !== 'none' && +os.opacity > 0 && os.visibility !== 'hidden')
      out.push({ d: String(el.className || '').slice(0, 50), left: Math.round(r.left), top: Math.round(r.top), right: Math.round(r.right), bottom: Math.round(r.bottom), w: Math.round(r.width), h: Math.round(r.height) });
  });
  return out;
}

function verdictFor(name, perVp) {
  const hard = [], soft = [];
  const maxOverflow = Math.max(...perVp.map((m) => m.docOverflowX));
  if (maxOverflow > 2) hard.push(`页面横溢 +${maxOverflow}px`);
  const worstH = perVp.flatMap((m) => m.hContainers).sort((a, b) => b.sw - a.sw)[0];
  if (TABLE_CRITICAL.has(name) && worstH && worstH.sw >= 700) hard.push(`表格横滑 ${worstH.sw}px（${worstH.d.slice(0, 40)}）`);
  else if (worstH) soft.push(`横滑容器 ${worstH.sw}px`);
  const m390 = perVp[0];
  if (CREATE_PRIMARY[name] && m390 && !m390.primary.some((p) => CREATE_PRIMARY[name].test(p.t) && p.inView))
    hard.push('主操作不在首屏');
  if (m390 && m390.headerTopAfterScroll !== null && m390.headerTopAfterScroll !== undefined && m390.headerTopAfterScroll !== 0)
    hard.push(`顶栏未粘顶 top=${m390.headerTopAfterScroll}`);
  const under = Math.max(...perVp.map((m) => m.touchUnder44));
  const total = Math.max(...perVp.map((m) => m.touchTotal));
  if (under > 0) soft.push(`触控<44px ${under}/${total}`);
  const b14 = Math.max(...perVp.map((m) => m.below14));
  if (b14 > 0) soft.push(`正文<14px 叶子${b14}个`);
  return { status: hard.length ? '不合格' : soft.length ? '有条件合格' : '合格', hard, soft };
}

async function unlock(page) {
  const inp = page.locator('#unlock-password');
  if (await inp.isVisible().catch(() => false)) {
    const v = await inp.inputValue().catch(() => '');
    if (!v) await inp.fill(TOKEN);
    await page.locator('.unlock-button').click().catch(() => {});
    await page.waitForTimeout(1800);
    return true;
  }
  return false;
}

async function tryRole(page, re) {
  try {
    const loc = page.getByRole('button', { name: re }).first();
    await loc.waitFor({ state: 'visible', timeout: 5000 }).catch(() => {});
    if (await loc.isVisible().catch(() => false)) {
      await loc.scrollIntoViewIfNeeded().catch(() => {});
      await loc.click({ timeout: 4000 });
      await page.waitForTimeout(900);
      return true;
    }
  } catch { /* 记录为未触发 */ }
  return false;
}

async function closeModal(page) {
  // getByRole(/取消/) 会命中其它隐藏弹窗的同名按钮，故直接点 DOM 里真正可见的取消/关闭/×
  for (let i = 0; i < 3; i++) {
    const open = await page.evaluate(modalMeasureFn).catch(() => []);
    if (!open || !open.length) break;
    await page.keyboard.press('Escape').catch(() => {});
    await page.waitForTimeout(300);
    await page.evaluate(() => {
      const vis = (el) => { const r = el.getBoundingClientRect(); const s = getComputedStyle(el); return r.width > 0 && r.height > 0 && s.display !== 'none' && s.visibility !== 'hidden'; };
      const btns = [...document.querySelectorAll('button')].filter((b) => vis(b) && /取消|关闭|CANCEL|Cancel/.test(b.innerText || b.getAttribute('aria-label') || ''));
      if (btns.length) { btns[btns.length - 1].click(); return; }
      const x = [...document.querySelectorAll('button')].find((b) => vis(b) && (b.innerText || '').trim() === '×');
      if (x) x.click();
    }).catch(() => {});
    await page.waitForTimeout(500);
  }
}

async function fetchFirstAgentId() {
  try {
    const r = await (await fetch(BASE + '/api/agents', { headers: { 'X-Admin-Token': TOKEN } })).json();
    const items = r?.data?.items || r?.items || r?.data || [];
    return Array.isArray(items) && items[0] ? items[0].id : '';
  } catch { return ''; }
}

async function main() {
  fs.mkdirSync(OUT, { recursive: true });
  const browser = await chromium.launch({ executablePath: CHROMIUM_PATH, args: ['--no-sandbox'] });
  // hasTouch=true 使 (pointer: coarse) 生效，与真机一致（44px 触控修复只在此口径下量得到）
  const ctx = await browser.newContext({ hasTouch: true });
  await ctx.addInitScript((tok) => {
    try {
      sessionStorage.setItem('noder_admin_token', tok);
      localStorage.setItem('noder_theme', 'dark');
      localStorage.setItem('noder_locale', 'zh');
    } catch { /* ignore */ }
  }, TOKEN);
  const page = await ctx.newPage();
  const shot = (file) => page.screenshot({ path: path.join(OUT, file) });
  const goPath = async (p) => {
    await page.evaluate((x) => { history.pushState({}, '', x); dispatchEvent(new PopStateEvent('popstate')); scrollTo(0, 0); }, p);
    await page.waitForTimeout(1600);
    await page.evaluate(() => scrollTo(0, 0));
  };

  // 初始加载 + 解锁屏留档
  await page.setViewportSize({ width: VIEWPORTS[0].w, height: VIEWPORTS[0].h });
  await page.goto(BASE + '/nodes', { waitUntil: 'domcontentloaded', timeout: 25000 }).catch(() => {});
  await page.waitForTimeout(1200);
  const lockVisible = await page.locator('#unlock-password').isVisible().catch(() => false);
  let lockMeasure = null;
  if (lockVisible) {
    lockMeasure = await page.evaluate(measureFn);
    await shot(`unlock-screen-${VIEWPORTS[0].w}.png`);
  }
  await unlock(page);
  await page.waitForTimeout(1200);

  const results = {}; // name -> { perVp: [measure...], modals, drawer }
  const pages = ONLY ? PAGES.filter((p) => ONLY.includes(p.name)) : PAGES;
  for (const vp of VIEWPORTS) {
    await page.setViewportSize({ width: vp.w, height: vp.h });
    for (const pg of pages) {
      console.log(`[${vp.w}] ${pg.name} ${pg.path}`);
      if (pg.path !== '/nodes' || vp !== VIEWPORTS[0]) await goPath(pg.path);
      else { await page.evaluate(() => scrollTo(0, 0)); await page.waitForTimeout(1200); }
      const m = await page.evaluate(measureFn);
      await shot(`${pg.name}-${vp.w}-top.png`);
      await page.evaluate(() => scrollTo(0, Math.min(900, document.documentElement.scrollHeight)));
      await page.waitForTimeout(650);
      m.headerTopAfterScroll = await page.evaluate(() => {
        const hdr = document.querySelector('header') || document.querySelector('[class*=topbar]');
        return hdr ? Math.round(hdr.getBoundingClientRect().top) : null;
      });
      await shot(`${pg.name}-${vp.w}-scrolled.png`);
      await page.evaluate(() => scrollTo(0, 0));
      await page.waitForTimeout(350);
      (results[pg.name] ??= { perVp: [], modals: {} }).perVp.push(m);
      // 关键弹窗与抽屉仅在第一档视口拍
      if (vp === VIEWPORTS[0]) {
        if (pg.name === 'nodes') {
          await page.getByRole('button', { name: /Menu/ }).first().click().catch(() => {});
          await page.waitForTimeout(900);
          await shot('nodes-390-drawer.png');
          results.nodes.drawer = await page.evaluate(() => {
            const d = document.querySelector('dialog.mobile-drawer-dialog');
            return d ? { open: !!d.open, text: d.innerText.slice(0, 200) } : null;
          });
          await page.keyboard.press('Escape').catch(() => {});
          await page.evaluate(() => { const d = document.querySelector('dialog.mobile-drawer-dialog'); if (d && d.open) d.close(); });
          await page.waitForTimeout(500);
        }
        await closeModal(page); // 上页残留弹窗（如 App 级 Token 弹窗）先关干净，避免 overlay 拦截点击
        for (const [key, mode, param] of MODALS[pg.name] || []) {
          let hit = false;
          if (mode === 'role') hit = await tryRole(page, param);
          else if (mode === 'dom-text') hit = await page.evaluate((t) => {
            const b = [...document.querySelectorAll('button')].find((x) => (x.innerText || '').includes(t));
            if (!b) return false; b.click(); return true;
          }, param).catch(() => false);
          else if (mode === 'dom-row') hit = await page.evaluate(() => {
            const row = document.querySelector('tbody tr');
            const cell = row && row.querySelector('td');
            if (!cell) return false;
            cell.click();
            return true;
          }).catch(() => false);
          if (hit) {
            await page.waitForTimeout(600);
            results[pg.name].modals[key] = await page.evaluate(modalMeasureFn);
            await shot(`${pg.name}-390-${key}-modal.png`);
            await closeModal(page);
          } else {
            results[pg.name].modals[key] = '未触发';
          }
        }
      }
    }
  }

  // ---- Agent 详情：应用内点击进入内嵌构建 + P0 deeplink/asset 检查（第二页签）----
  const page2 = await ctx.newPage();
  const agentId = await fetchFirstAgentId();
  const p0 = {};
  let detail = { attempted: false, reachedEmbedded: false, embedded: null, dev: null };
  if (agentId && (!ONLY || ONLY.includes('agent-detail'))) {
    detail.attempted = true;
    await page2.setViewportSize({ width: VIEWPORTS[0].w, height: VIEWPORTS[0].h });
    await page2.goto(BASE + '/agents', { waitUntil: 'domcontentloaded', timeout: 25000 }).catch(() => {});
    await page2.waitForTimeout(1300);
    await unlock(page2);
    await page2.waitForTimeout(1200);
    await page2.evaluate(() => {
      const b = [...document.querySelectorAll('tbody button')].find((x) => x.innerText.trim() === 'Xray 控制');
      if (b) { b.scrollIntoView({ block: 'center', inline: 'center' }); b.click(); }
    }).catch(() => {});
    await page2.waitForTimeout(2200);
    const landed = await page2.evaluate(() => ({
      url: location.href,
      hasBack: document.body.innerText.includes('返回 Agent 列表'),
      toast: (document.querySelector('.toast-container')?.innerText || '').slice(0, 160),
    }));
    detail.reachedEmbedded = landed.url.includes('/agents/') && landed.hasBack;
    detail.toast = landed.toast;
    await page2.screenshot({ path: path.join(OUT, `agent-detail-390-${detail.reachedEmbedded ? 'top' : 'bounce-attempt'}.png`) });
    if (detail.reachedEmbedded) {
      detail.embedded = [];
      for (const vp of VIEWPORTS) {
        await page2.setViewportSize({ width: vp.w, height: vp.h });
        await page2.evaluate(() => scrollTo(0, 0));
        await page2.waitForTimeout(600);
        detail.embedded.push(await page2.evaluate(measureFn));
        await page2.screenshot({ path: path.join(OUT, `agent-detail-${vp.w}-top.png`) });
        await page2.evaluate(() => scrollTo(0, Math.min(900, document.documentElement.scrollHeight)));
        await page2.waitForTimeout(600);
        await page2.screenshot({ path: path.join(OUT, `agent-detail-${vp.w}-scrolled.png`) });
        await page2.evaluate(() => scrollTo(0, 0));
      }
    }
    if (DEV_BASE) {
      detail.dev = [];
      for (const vp of VIEWPORTS) {
        await page2.setViewportSize({ width: vp.w, height: vp.h });
        await page2.goto(`${DEV_BASE}/agents/${agentId}`, { waitUntil: 'domcontentloaded', timeout: 30000 }).catch(() => {});
        await page2.waitForTimeout(1500);
        await unlock(page2);
        await page2.waitForTimeout(2000);
        const ok = await page2.evaluate(() => document.body.innerText.includes('返回 Agent 列表'));
        if (!ok) { detail.dev = null; break; }
        detail.dev.push(await page2.evaluate(measureFn));
        await page2.screenshot({ path: path.join(OUT, `agent-detail-dev-${vp.w}-top.png`) });
        await page2.evaluate(() => scrollTo(0, Math.min(900, document.documentElement.scrollHeight)));
        await page2.waitForTimeout(600);
        await page2.screenshot({ path: path.join(OUT, `agent-detail-dev-${vp.w}-scrolled.png`) });
        await page2.evaluate(() => scrollTo(0, 0));
      }
    }
  }
  // P0-1a 深链 JS 的 MIME；P0-1b 深链页面直达
  try {
    const home = await (await fetch(BASE + '/')).text();
    const src = (home.match(/src="([^"]+\.js)"/) || [])[1];
    if (src) {
      const abs = src.startsWith('/') ? src : '/' + src.replace(/^\.\//, '');
      const rAbs = await fetch(BASE + abs);
      const ctAbs = rAbs.headers.get('content-type') || '';
      const deep = '/agents' + abs; // 旧相对解析在二级路由下会误请求的路径
      const rDeep = await fetch(BASE + deep);
      const ctDeep = rDeep.headers.get('content-type') || '';
      p0.deepLinkAsset = {
        pass: rAbs.status === 200 && ctAbs.includes('javascript') && !(rDeep.status === 200 && ctDeep.includes('text/html')),
        absUrl: abs, absStatus: rAbs.status, absContentType: ctAbs,
        deepUrl: deep, deepStatus: rDeep.status, deepContentType: ctDeep,
      };
    } else p0.deepLinkAsset = { pass: false, error: '首页未解析出 JS src' };
  } catch (e) { p0.deepLinkAsset = { pass: false, error: String(e).slice(0, 160) }; }
  p0.inAppClick = detail.attempted
    ? { pass: detail.reachedEmbedded === true, toast: detail.toast || '', note: detail.reachedEmbedded ? '点「Xray 控制」后停留在详情页' : '点击后弹回列表（或未进入详情）' }
    : { pass: null, skipped: true, note: '--only 未包含 agent-detail，跳过' };
  if (agentId) {
    await page2.setViewportSize({ width: VIEWPORTS[0].w, height: VIEWPORTS[0].h });
    await page2.goto(`${BASE}/agents/${agentId}`, { waitUntil: 'domcontentloaded', timeout: 25000 }).catch(() => {});
    await page2.waitForTimeout(1800);
    await unlock(page2);
    await page2.waitForTimeout(2000);
    const info = await page2.evaluate(() => ({
      appChildren: document.querySelector('#app')?.children.length ?? 0,
      hasBack: document.body.innerText.includes('返回 Agent 列表'),
      textHead: document.body.innerText.slice(0, 120),
    }));
    p0.deepLinkPage = { pass: info.appChildren > 0 && info.hasBack, ...info };
  } else {
    p0.deepLinkPage = { pass: false, error: '未取到 agent id（种子未跑？）' };
  }

  // ---- 汇总判定 ----
  const rows = [];
  let failCount = 0;
  if (lockMeasure) {
    const v = verdictFor('unlock-screen', [lockMeasure]);
    rows.push({ name: 'unlock-screen（解锁屏）', ...v });
    if (v.status === '不合格') failCount++;
  }
  for (const pg of PAGES) {
    const r = results[pg.name];
    if (!r) continue;
    const v = verdictFor(pg.name, r.perVp);
    rows.push({ name: pg.name, ...v });
    if (v.status === '不合格') failCount++;
  }
  if (!ONLY || ONLY.includes('agent-detail')) {
    const src = detail.embedded || detail.dev;
    const v = verdictFor('agent-detail', src || []);
    const hard = [...v.hard];
    if (!detail.reachedEmbedded) hard.unshift('内嵌构建应用内进不去（P0-1）');
    const status = hard.length ? '不合格' : v.status;
    if (status === '不合格') failCount++;
    rows.push({ name: 'agent-detail', status, hard, soft: v.soft, source: detail.embedded ? 'embedded' : detail.dev ? 'vite-dev(旁路)' : '不可达' });
  }
  const p0Fails = [p0.deepLinkAsset, p0.inAppClick, p0.deepLinkPage].filter((x) => x && x.pass === false).length;

  const lines = [];
  lines.push('# 移动端 UI 复测摘要（scripts/mobile-audit 自动生成）');
  lines.push('');
  lines.push(`- 时间：${new Date().toISOString()}`);
  lines.push(`- 后端（内嵌构建）：${BASE}${DEV_BASE ? `；详情旁路 dev：${DEV_BASE}` : ''}`);
  lines.push(`- 视口：${VIEWPORTS.map((v) => `${v.w}x${v.h}`).join('、')}；截图与明细见同目录 results.json`);
  lines.push('');
  lines.push('## P0 回归检查（二级路由相对 base）');
  lines.push('');
  lines.push('| 检查 | 结果 | 证据 |');
  lines.push('|---|---|---|');
  lines.push(`| JS 资源在正确路径可加载且深路径不返 HTML | ${p0.deepLinkAsset?.pass ? 'PASS' : 'FAIL'} | 绝对路径 ${p0.deepLinkAsset?.absUrl || ''} → ${p0.deepLinkAsset?.absStatus ?? '?'} ${p0.deepLinkAsset?.absContentType || ''}；误解析深路径 → ${p0.deepLinkAsset?.deepStatus ?? '?'} ${p0.deepLinkAsset?.deepContentType || p0.deepLinkAsset?.error || ''} |`);
  lines.push(`| 应用内点「Xray 控制」进详情 | ${p0.inAppClick.pass === null ? 'SKIP' : p0.inAppClick.pass ? 'PASS' : 'FAIL'} | ${p0.inAppClick.note}${p0.inAppClick.toast ? `；toast：${p0.inAppClick.toast.replace(/\n/g, ' ')}` : ''} |`);
  lines.push(`| 深链直达详情页（整页刷新） | ${p0.deepLinkPage?.pass ? 'PASS' : 'FAIL'} | appChildren=${p0.deepLinkPage?.appChildren ?? '?'}；${(p0.deepLinkPage?.textHead || p0.deepLinkPage?.error || '').replace(/\n/g, ' ').slice(0, 90)} |`);
  lines.push('');
  lines.push('## 逐页判定（发布闸：横溢/遮挡、触控≥44、正文≥14、主操作首屏、粘顶、弹窗贴合）');
  lines.push('');
  lines.push('| 页面 | 判定 | 硬性原因 | 提示（软性） |');
  lines.push('|---|---|---|---|');
  for (const r of rows) lines.push(`| ${r.name} | ${r.status} | ${r.hard.join('；') || '—'} | ${r.soft.join('；') || '—'} |`);
  lines.push('');
  lines.push('## 弹窗与抽屉（390 档矩形，单位 px；空=未量到打开态，另看截图）');
  lines.push('');
  for (const [name, r] of Object.entries(results)) {
    const ms = Object.entries(r.modals || {}).map(([k, v]) => `${k}: ${Array.isArray(v) ? JSON.stringify(v) : v}`).join('；');
    if (ms) lines.push(`- ${name}：${ms}`);
  }
  if (results.nodes?.drawer) lines.push(`- nodes 抽屉：${JSON.stringify(results.nodes.drawer)}`);
  lines.push('');
  lines.push('> 视觉观感（裁切、遮挡、对齐）以同目录截图人工抽查为准；本摘要仅自动量测项。基线对比见 docs/mobile-ui-audit-20261227.md。');
  fs.writeFileSync(path.join(OUT, 'summary.md'), lines.join('\n') + '\n');
  fs.writeFileSync(path.join(OUT, 'results.json'), JSON.stringify({ base: BASE, devBase: DEV_BASE, p0, detail, lockMeasure, results, rows }, null, 1));

  await browser.close();
  console.log(`\n摘要：${path.join(OUT, 'summary.md')}`);
  console.log(`不合格页面 ${failCount} 个，P0 失败 ${p0Fails}/3 项`);
  process.exit(failCount > 0 || p0Fails > 0 ? 1 : 0);
}

main().catch((e) => { console.error(e); process.exit(2); });
