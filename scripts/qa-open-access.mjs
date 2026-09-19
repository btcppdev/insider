import { mkdir } from "node:fs/promises";
import { chromium } from "playwright";

const baseURL = process.env.INSIDER_QA_URL || "http://127.0.0.1:8890";
const chromePath = process.env.PLAYWRIGHT_CHROME_PATH || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const outputDir = process.env.INSIDER_QA_OUTPUT || "target/qa";

await mkdir(outputDir, { recursive: true });
const browser = await chromium.launch({ executablePath: chromePath, headless: true });
const page = await browser.newPage({ viewport: { width: 1440, height: 1100 }, deviceScaleFactor: 1 });
const errors = [];
page.on("pageerror", (error) => errors.push(`page: ${error.message}`));
page.on("console", (message) => {
  if (message.type() === "error") errors.push(`console: ${message.text()}`);
});

try {
  await page.goto(`${baseURL}/auth/demo`, { waitUntil: "networkidle" });
  await page.goto(`${baseURL}/studio/articles/seed-1/edit`, { waitUntil: "networkidle" });
  await page.locator('select[name="access"]').selectOption("members");
  await Promise.all([
    page.waitForURL("**/studio/articles/seed-1/edit?notice=**"),
    page.getByRole("button", { name: "Save draft" }).click(),
  ]);

  const campaignEditor = page.locator(".open-access-editor");
  if ((await campaignEditor.count()) !== 1) {
    await page.screenshot({ path: `${outputDir}/editor-debug.png`, fullPage: true });
    throw new Error(`campaign editor missing at ${page.url()}`);
  }
  await Promise.all([
    page.waitForURL("**/studio/articles/seed-1/edit?notice=**"),
    page.getByRole("button", { name: "Enable campaign" }).click(),
  ]);
  await page.goto(`${baseURL}/p/bitcoin-core-30-policy-surface`, { waitUntil: "networkidle" });
  await page.locator("#fund-open-access").screenshot({ path: `${outputDir}/open-access-campaign.png` });
  await page.screenshot({ path: `${outputDir}/open-access-article.png`, fullPage: true });

  await page.goto(`${baseURL}/studio/earnings`, { waitUntil: "networkidle" });
  await page.screenshot({ path: `${outputDir}/earnings-giving.png`, fullPage: true });

  await page.goto(`${baseURL}/p/bitcoin-core-30-policy-surface`, { waitUntil: "networkidle" });
  const campaignText = await page.locator("#fund-open-access").innerText();
  if (!campaignText.includes("$2.10") || !campaignText.includes("$2,100")) {
    throw new Error(`campaign pricing missing from rendered UI: ${campaignText}`);
  }
  if (errors.length > 0) {
    throw new Error(errors.join("\n"));
  }
  console.log(`Open-access and earnings UI verified. Screenshots: ${outputDir}`);
} finally {
  await browser.close();
}
