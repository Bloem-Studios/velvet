import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";
import {
  formatPolicyDate,
  formatPolicyNumber,
  resolveContentPresentation,
  resolvePolicyLocale,
  resolvePolicyMessage,
  toWebAccessibilityAttributes,
  validatePresentationPolicyCase,
} from "../dist/index.js";

const fixture = JSON.parse(
  await readFile(
    resolve(
      import.meta.dirname,
      "../../../api/fixtures/presentation-policy-cases.json",
    ),
    "utf8",
  ),
);
const byId = Object.fromEntries(
  fixture.cases.map((entry) => [
    entry.policy.id,
    { ...entry.policy, expected: entry.expected },
  ]),
);
const web = byId["web-french-custom-copy"];
assert.equal(resolvePolicyLocale(web.locale), "fr");
assert.equal(
  resolvePolicyMessage(web.locale, "library.title"),
  "Ma bibliothèque",
);
assert.equal(
  resolvePolicyMessage(web.locale, "unknown.fallback"),
  "Fallback message",
);
assert.equal(resolvePolicyMessage(web.locale, "missing.key"), "missing.key");
assert.equal(resolvePolicyLocale(web.locale), web.expected.resolvedLocale);
assert.ok(
  formatPolicyNumber(web.locale, 1234.5).includes(
    web.expected.numberDecimalSeparator,
  ),
);
const formattedDate = formatPolicyDate(
  web.locale,
  new Date("2026-08-11T00:00:00Z"),
);
assert.ok(formattedDate.includes(web.expected.dateYear));
assert.ok(
  formattedDate
    .toLowerCase()
    .includes(web.expected.dateMonthToken.toLowerCase()),
);
assert.ok(formattedDate.includes(web.expected.dateDay));
assert.equal(resolvePolicyLocale(byId["mobile-locale-fallback"].locale), "en");
assert.equal(resolvePolicyLocale(byId["xr-gaze-language-order"].locale), "en-US");
assert.equal(
  resolvePolicyMessage(
    {
      ...web.locale,
      customTranslations: { "library.title": "" },
    },
    "library.title",
  ),
  "",
);

const tv = byId["tv-sfw-presentation"];
assert.deepEqual(resolveContentPresentation(tv), {
  imageTreatment: "placeholder",
  labels: { scene: "Feature", performer: "Cast" },
  visibleFields: ["title", "studio"],
  hiddenFields: ["performers", "tags", "group"],
});
assert.deepEqual(toWebAccessibilityAttributes(tv.accessibility), {
  fontSize: "1.35rem",
  reducedMotion: true,
  contrast: "high",
  focus: "always",
  ariaLabel: "Play feature",
  inputMode: "remote",
});

assert.doesNotThrow(() =>
  resolveContentPresentation(byId["isolated-demo-catalog"]),
);
assert.throws(
  () =>
    resolveContentPresentation({
      ...byId["isolated-demo-catalog"],
      environment: "production",
    }),
  /cannot use demo data/,
);
assert.throws(
  () =>
    validatePresentationPolicyCase({
      ...tv,
      category: {
        ...tv.category,
        hiddenFields: [...tv.category.hiddenFields, "title"],
      },
    }),
  /partition/,
);
