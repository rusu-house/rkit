const { chromium } = require("playwright");
const { pathToFileURL } = require("node:url");

(async () => {
  const browser = await chromium.launch({ channel: "chrome", headless: true });
  try {
    const page = await browser.newPage({ offline: true });
    await page.goto(pathToFileURL("index.html").href);
    await page.getByRole("button", { name: "Save" }).click({ timeout: 5000 });
    const result = page.locator("output");
    process.exitCode = (await result.isVisible()) && await result.innerText() === "saved" ? 0 : 1;
  } finally {
    await browser.close();
  }
})().catch(() => { process.exitCode = 2; });
