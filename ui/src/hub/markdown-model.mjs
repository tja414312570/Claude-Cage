import { marked } from "marked";

/**
 * Checks whether a Markdown link href uses a safe, allowed protocol.
 * Blocks javascript:, data:, vbscript:, file:, etc.
 */
export function isSafeMarkdownHref(href) {
  const raw = String(href || "").trim();
  if (!raw) return false;
  if (raw.startsWith("#")) return true;
  try {
    const parsed = new URL(raw, "https://example.invalid");
    if (!raw.includes(":") && raw.startsWith("/") && !raw.startsWith("//")) {
      return true;
    }
    return parsed.protocol === "http:" || parsed.protocol === "https:" || parsed.protocol === "mailto:";
  } catch {
    return false;
  }
}

/**
 * Lexes Markdown text with GFM enabled and returns the marked token list.
 */
export function tokenizeMarkdown(content) {
  if (!content || typeof content !== "string") return [];
  return marked.lexer(content, { gfm: true, breaks: false });
}
