import assert from "node:assert/strict";
import test from "node:test";
import { isSafeMarkdownHref, tokenizeMarkdown } from "./hub/markdown-model.mjs";

test("isSafeMarkdownHref permits safe protocols and blocks script URIs", () => {
  assert.equal(isSafeMarkdownHref("https://claude.ai/login"), true);
  assert.equal(isSafeMarkdownHref("http://localhost:17760/#apps"), true);
  assert.equal(isSafeMarkdownHref("mailto:test@example.com"), true);
  assert.equal(isSafeMarkdownHref("#section"), true);
  assert.equal(isSafeMarkdownHref("javascript:alert(1)"), false);
  assert.equal(isSafeMarkdownHref("data:text/html,<script>alert(1)</script>"), false);
  assert.equal(isSafeMarkdownHref("vbscript:msgbox(1)"), false);
});

test("tokenizeMarkdown parses headings, lists, tables, and raw html tokens separately", () => {
  const tokens = tokenizeMarkdown("# 一键自动化\n\n- 支持注册\n\n| 列A | 列B |\n| --- | --- |\n| 1 | 2 |\n\n<script>alert(1)</script>");
  assert.equal(tokens.some(t => t.type === "heading" && t.depth === 1), true);
  assert.equal(tokens.some(t => t.type === "list"), true);
  assert.equal(tokens.some(t => t.type === "table"), true);
  assert.equal(tokens.some(t => t.type === "html"), true);
});
