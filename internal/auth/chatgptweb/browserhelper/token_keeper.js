'use strict';

const fs = require('fs');
const path = require('path');

const SESSION_COOKIE = '__Secure-next-auth.session-token';

// Site defaults are chatgpt.com; other providers (gemini-web) pass their own on stdin.
function siteOf(input) {
  return {
    startUrl: input.start_url || 'https://chatgpt.com/',
    loginCookie: input.login_cookie || SESSION_COOKIE,
    cookieDomains: Array.isArray(input.cookie_domains) && input.cookie_domains.length ? input.cookie_domains : ['chatgpt.com'],
    pageUrlPrefix: input.page_url_prefix || 'https://chatgpt.com/',
  };
}

// NextAuth splits large session cookies into name.0, name.1, ...; join them in order.
function sessionTokenFrom(cookies, name) {
  const whole = cookies.find((c) => c.name === name);
  if (whole) {
    return whole.value;
  }
  return cookies
    .filter((c) => /^\d+$/.test(c.name.slice(name.length + 1)) && c.name.startsWith(name + '.'))
    .sort((a, b) => Number(a.name.slice(name.length + 1)) - Number(b.name.slice(name.length + 1)))
    .map((c) => c.value)
    .join('');
}

function emit(doc) {
  process.stdout.write(JSON.stringify(doc));
}

function fail(error, exitCode) {
  const err = new Error(error);
  err.helperError = error;
  err.exitCode = exitCode;
  throw err;
}

function emitAndExit(error, exitCode) {
  emit({ version: 1, error });
  process.exit(exitCode);
}

function readStdin() {
  try {
    return fs.readFileSync(0, 'utf8');
  } catch (err) {
    return '';
  }
}

function detectBrowser(explicit) {
  if (explicit) {
    return explicit;
  }
  const candidates = [];
  if (process.platform === 'darwin') {
    candidates.push(
      '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
      '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
      '/Applications/Chromium.app/Contents/MacOS/Chromium'
    );
  } else if (process.platform === 'win32') {
    const local = process.env.LOCALAPPDATA || '';
    const programFiles = process.env.PROGRAMFILES || 'C:\Program Files';
    candidates.push(
      path.join(local, 'BraveSoftware', 'Brave-Browser', 'Application', 'brave.exe'),
      path.join(programFiles, 'Google', 'Chrome', 'Application', 'chrome.exe'),
      path.join(programFiles, 'Chromium', 'Application', 'chrome.exe')
    );
  } else {
    candidates.push(
      '/usr/bin/brave-browser',
      '/usr/bin/brave',
      '/usr/bin/google-chrome',
      '/usr/bin/chromium',
      '/usr/bin/chromium-browser'
    );
  }
  for (const candidate of candidates) {
    if (candidate && fs.existsSync(candidate)) {
      return candidate;
    }
  }
  return '';
}

// --- Browser without automation ------------------------------------------------------------
// Sites (ChatGPT, Cloudflare, Google sign-in) block browsers that Puppeteer drives, and
// Puppeteer's mock keychain on macOS cannot decrypt cookies saved by a normal launch (it
// silently loses the login). Login and refresh therefore start the browser as a plain
// process with the real keychain and use only browser-level DevTools calls (cookies, tab
// list); no page is ever attached or scripted.

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function cdpConnect(wsUrl) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(wsUrl);
    const pending = new Map();
    let nextId = 0;
    ws.onmessage = (event) => {
      const msg = JSON.parse(event.data);
      const waiter = msg.id && pending.get(msg.id);
      if (!waiter) {
        return;
      }
      pending.delete(msg.id);
      if (msg.error) {
        waiter.reject(new Error(msg.error.message || 'cdp_error'));
      } else {
        waiter.resolve(msg.result || {});
      }
    };
    ws.onclose = () => {
      for (const waiter of pending.values()) {
        waiter.reject(new Error('cdp_closed'));
      }
      pending.clear();
    };
    ws.onerror = () => reject(new Error('cdp_connect_failed'));
    ws.onopen = () =>
      resolve({
        send(method, params, sessionId) {
          return new Promise((res, rej) => {
            const msg = { id: ++nextId, method, params: params || {} };
            if (sessionId) {
              msg.sessionId = sessionId;
            }
            pending.set(msg.id, { resolve: res, reject: rej });
            ws.send(JSON.stringify(msg));
          });
        },
        close() {
          try {
            ws.close();
          } catch (err) {
            // Already closed.
          }
        },
      });
  });
}

async function waitDevToolsEndpoint(profileDir, child) {
  const file = path.join(profileDir, 'DevToolsActivePort');
  for (let i = 0; i < 120; i++) {
    if (child.exitCode !== null) {
      fail('browser_login_required', 0);
    }
    try {
      const [port, wsPath] = fs.readFileSync(file, 'utf8').split('\n');
      if (port && wsPath) {
        return 'ws://127.0.0.1:' + port.trim() + wsPath.trim();
      }
    } catch (err) {
      // Not written yet.
    }
    await sleep(250);
  }
  fail('browser_failed', 1);
}

function siteCookies(all, site) {
  return (all || []).filter((c) => site.cookieDomains.some((d) => String(c.domain || '').endsWith(d)));
}

// waitSiteSettled waits until a tab of the site exists whose title is no longer Cloudflare's
// "Just a moment" check, and stays so for a few seconds. It reads tab metadata at browser
// level only: attaching to the page (Runtime.evaluate) is what makes Cloudflare repeat the
// "Verify you are human" challenge.
async function waitSiteSettled(cdp, timeoutMs, child, site) {
  const started = Date.now();
  let settledSince = 0;
  while (Date.now() - started < timeoutMs && child.exitCode === null) {
    const { targetInfos } = await cdp.send('Target.getTargets');
    const page = (targetInfos || []).find((t) => t.type === 'page' && String(t.url || '').startsWith(site.pageUrlPrefix));
    const ready = page && page.title && !/just a moment|verify you are human|attention required/i.test(page.title);
    if (!ready) {
      settledSince = 0;
    } else if (!settledSince) {
      settledSince = Date.now();
    } else if (Date.now() - settledSince >= 3000) {
      return true;
    }
    await sleep(1000);
  }
  return false;
}

async function closePageTabs(cdp) {
  try {
    const { targetInfos } = await cdp.send('Target.getTargets');
    for (const target of targetInfos || []) {
      if (target.type === 'page') {
        await Promise.race([cdp.send('Target.closeTarget', { targetId: target.targetId }), sleep(2000)]);
      }
    }
  } catch (err) {
    // Tabs may already be gone.
  }
}

async function runBrowser(input) {
  // Visible login waits for the user; refresh runs offscreen and fails fast when logged out.
  const waitForLogin = input.mode === 'login' && input.offscreen !== true;
  const site = siteOf(input);
  const executablePath = detectBrowser(input.browser_executable || '');
  if (!executablePath) {
    fail('browser_not_found', 1);
  }
  try {
    fs.unlinkSync(path.join(input.profile_dir, 'DevToolsActivePort'));
  } catch (err) {
    // No stale endpoint file.
  }
  // Drop saved tab sessions so the browser opens only the site instead of restoring old tabs.
  for (const dir of [path.join(input.profile_dir, 'Default', 'Sessions'), path.join(input.profile_dir, 'Sessions')]) {
    fs.rmSync(dir, { recursive: true, force: true });
  }
  const args = [
    '--user-data-dir=' + input.profile_dir,
    '--remote-debugging-port=0',
    '--no-first-run',
    '--no-default-browser-check',
    '--hide-crash-restore-bubble',
  ];
  // Profiles inherited from Puppeteer tools (e.g. gpt2api's bot_profile) stored their cookies
  // with Puppeteer's mock keychain; opening them with the real keychain loses the login.
  if (fs.existsSync(path.join(input.profile_dir, '.phoenix-mock-keychain'))) {
    args.push('--use-mock-keychain');
  }
  if (waitForLogin) {
    args.push('--window-size=1280,900');
  } else {
    args.push('--window-position=-3000,-3000', '--window-size=800,600');
  }
  if (input.proxy_url) {
    args.push('--proxy-server=' + input.proxy_url);
  }
  args.push(site.startUrl);
  const { spawn } = require('child_process');
  const child = spawn(executablePath, args, { stdio: 'ignore' });
  const stop = () => {
    try {
      child.kill('SIGTERM');
    } catch (err) {
      // Already gone.
    }
  };
  process.on('SIGTERM', () => {
    stop();
    process.exit(143);
  });
  process.on('SIGINT', () => {
    stop();
    process.exit(130);
  });

  let cdp;
  try {
    cdp = await cdpConnect(await waitDevToolsEndpoint(input.profile_dir, child));
    const timeoutMs = waitForLogin
      ? Math.max(1, Number(input.login_timeout_seconds) || 600) * 1000
      : 30000; // enough for chatgpt.com to load and refresh its session cookie
    const started = Date.now();
    let loggedIn = false;
    while (Date.now() - started < timeoutMs) {
      if (child.exitCode !== null) {
        break;
      }
      const { cookies } = await cdp.send('Storage.getCookies');
      if (siteCookies(cookies, site).some((c) => c.name === site.loginCookie || c.name.startsWith(site.loginCookie + '.'))) {
        loggedIn = true;
        break;
      }
      await sleep(3000);
    }
    if (!loggedIn) {
      fail('browser_login_required', 0);
    }
    // Let the site finish loading (and any Cloudflare check pass) before reading cookies.
    if (!(await waitSiteSettled(cdp, waitForLogin ? timeoutMs : 45000, child, site))) {
      fail('browser_login_required', 0);
    }
    const { userAgent } = await cdp.send('Browser.getVersion');
    const cookies = siteCookies((await cdp.send('Storage.getCookies')).cookies, site);
    const sessionToken = sessionTokenFrom(cookies, site.loginCookie);
    if (!sessionToken) {
      fail('browser_login_required', 0);
    }
    // The access token comes from the proxy's own /api/auth/session call with this session
    // token, so the page itself is never scripted.
    return {
      version: 1,
      access_token: '',
      session_token: sessionToken,
      expires: '',
      email: '',
      user_agent: userAgent || '',
      cookies: cookies.map((cookie) => ({
        name: cookie.name,
        value: cookie.value,
        domain: cookie.domain,
        path: cookie.path || '/',
        expires: cookie.expires > 0 ? cookie.expires : 0,
        secure: !!cookie.secure,
        http_only: !!cookie.httpOnly,
        same_site: cookie.sameSite || '',
      })),
    };
  } finally {
    if (cdp) {
      // Close the tabs first so the profile restores none on its next launch, then close the
      // browser gracefully to flush refreshed cookies; SIGTERM is the fallback.
      await closePageTabs(cdp);
      try {
        await Promise.race([cdp.send('Browser.close'), sleep(3000)]);
      } catch (err) {
        // The browser may already be closing.
      }
      cdp.close();
    }
    for (let i = 0; i < 20 && child.exitCode === null; i++) {
      await sleep(250);
    }
    if (child.exitCode === null) {
      stop();
    }
  }
}

async function main() {
  let input;
  try {
    input = JSON.parse(readStdin() || '{}');
  } catch (err) {
    emitAndExit('invalid_input', 1);
  }
  if (input.version !== 1 || !input.profile_dir) {
    emitAndExit('unsupported_version', 1);
  }
  try {
    emit(await runBrowser(input));
  } catch (err) {
    if (err && err.helperError) {
      emitAndExit(err.helperError, err.exitCode);
    }
    console.error('[chatgpt-web] browser failed:', err && err.message ? err.message : err);
    emitAndExit('browser_failed', 1);
  }
}

main();
