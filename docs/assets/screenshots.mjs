// Populates a fresh hytte instance with a short conversation and takes the
// README screenshots. Needs puppeteer-core and Chrome:
//
//   hytte -p 8123 -b 127.0.0.1 -d "$(mktemp -d)" &
//   npm i --no-save puppeteer-core
//   node docs/assets/screenshots.mjs http://127.0.0.1:8123 docs/assets
//
// Set CHROME to point at another Chrome/Chromium binary.
import puppeteer from "puppeteer-core";

const [base, out] = process.argv.slice(2);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const browser = await puppeteer.launch({
  executablePath: process.env.CHROME || "/usr/bin/google-chrome",
  headless: true,
  args: ["--no-sandbox", "--font-render-hinting=none"],
});

async function user(name) {
  const ctx = await browser.createBrowserContext();
  const page = await ctx.newPage();
  await page.setViewport({ width: 1200, height: 950, deviceScaleFactor: 2 });
  await page.goto(base + "/auth/login?register=1");
  const form = 'form[action="/auth/register"]';
  await page.type(`${form} input[name=username]`, name);
  await page.type(`${form} input[name=password]`, "correct-horse-battery");
  await page.type(`${form} input[name=password2]`, "correct-horse-battery");
  await Promise.all([page.waitForNavigation(), page.click(`${form} button[type=submit]`)]);
  await page.waitForFunction(() => (document.getElementById("ws-status") || {}).style?.color === "var(--green)");
  return page;
}

async function say(page, text) {
  await page.evaluate((t) => {
    document.getElementById("chat-input").value = t;
    sendChat();
  }, text);
  await sleep(500);
}

async function react(page, nth, emoji) {
  await page.evaluate(
    (n, e) => {
      const cards = document.querySelectorAll('[id^="msg-"]');
      reactMessage(cards[n].id.slice(4), e);
    },
    nth,
    emoji,
  );
  await sleep(300);
}

const ingrid = await user("ingrid");
const lars = await user("lars");
const sofia = await user("sofia");

await say(ingrid, "Morning all ☕ Release window is **14:00** today.");
await say(lars, "Pushed the fix for the login redirect 🎉\n\n```go\nif !sameOrigin(r) { return errForbidden }\n```");
await say(sofia, "Nice! Checklist before we ship:\n\n- ✅ tests green\n- ✅ changelog\n- ⏳ tag `v1.0.0`");
await say(ingrid, "I'll tag it after lunch 🥨\n\n> Who's in for the cabin trip on Friday? 🏔️");
await say(lars, "Count me in! I'll bring the *good* coffee :coffee:");

await react(ingrid, 1, "🎉");
await react(sofia, 1, "🎉");
await react(ingrid, 2, "👍");
await react(lars, 3, "🙋");
await react(sofia, 3, "🙋");
await react(ingrid, 4, "❤️");

await sofia.reload({ waitUntil: "networkidle0" });
await sleep(800);
await sofia.screenshot({ path: `${out}/screenshot-dark.png` });

await sofia.evaluate(() => toggleTheme());
await sleep(400);
await sofia.screenshot({ path: `${out}/screenshot-light.png` });

await browser.close();
