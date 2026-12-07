import React from "react";
import { isSafeMarkdownHref, tokenizeMarkdown } from "./markdown-model.mjs";

function renderInline(tokens, prefix) {
  if (!Array.isArray(tokens)) return null;
  return tokens.map((t, i) => {
    const key = `${prefix}-${i}`;
    switch (t.type) {
      case "text":
        return t.tokens ? <React.Fragment key={key}>{renderInline(t.tokens, key)}</React.Fragment> : t.text;
      case "escape":
        return t.text;
      case "codespan":
        return <code key={key}>{t.text}</code>;
      case "strong":
        return <strong key={key}>{renderInline(t.tokens, key)}</strong>;
      case "em":
        return <em key={key}>{renderInline(t.tokens, key)}</em>;
      case "del":
        return <del key={key}>{renderInline(t.tokens, key)}</del>;
      case "br":
        return <br key={key} />;
      case "link": {
        const inner = renderInline(t.tokens, key) || t.text || t.href;
        if (!isSafeMarkdownHref(t.href)) {
          return <span key={key}>{inner}</span>;
        }
        return (
          <a key={key} href={t.href} title={t.title || undefined} target="_blank" rel="noreferrer">
            {inner}
          </a>
        );
      }
      case "image":
        if (isSafeMarkdownHref(t.href) && /^https?:/i.test(t.href)) {
          return <img key={key} src={t.href} alt={t.text || ""} title={t.title || undefined} loading="lazy" />;
        }
        return t.text ? <span key={key}>[{t.text}]</span> : null;
      case "html":
        return null;
      default:
        return t.tokens ? <React.Fragment key={key}>{renderInline(t.tokens, key)}</React.Fragment> : (t.text || null);
    }
  });
}

function renderBlocks(tokens, prefix) {
  if (!Array.isArray(tokens)) return null;
  return tokens.map((t, i) => {
    const key = `${prefix}-${i}`;
    switch (t.type) {
      case "space":
        return null;
      case "heading": {
        const depth = Math.min(4, Math.max(1, t.depth || 1));
        const Tag = `h${depth}`;
        return <Tag key={key}>{renderInline(t.tokens, key) || t.text}</Tag>;
      }
      case "paragraph":
        return <p key={key}>{renderInline(t.tokens, key) || t.text}</p>;
      case "text":
        return t.tokens
          ? <React.Fragment key={key}>{renderInline(t.tokens, key)}</React.Fragment>
          : <React.Fragment key={key}>{t.text}</React.Fragment>;
      case "code":
        return (
          <pre key={key}>
            <code>{t.text}</code>
          </pre>
        );
      case "blockquote":
        return <blockquote key={key}>{renderBlocks(t.tokens, key)}</blockquote>;
      case "hr":
        return <hr key={key} />;
      case "list": {
        const ListTag = t.ordered ? "ol" : "ul";
        const start = t.ordered && t.start !== 1 ? t.start : undefined;
        return (
          <ListTag key={key} start={start}>
            {(t.items || []).map((item, idx) => (
              <li key={`${key}-${idx}`}>
                {item.task && (
                  <input type="checkbox" readOnly checked={Boolean(item.checked)} className="app-md-task" />
                )}
                {renderBlocks(item.tokens, `${key}-${idx}`)}
              </li>
            ))}
          </ListTag>
        );
      }
      case "table":
        return (
          <div key={key} className="app-md-table-wrap">
            <table>
              <thead>
                <tr>
                  {(t.header || []).map((cell, ci) => (
                    <th key={`${key}-h-${ci}`} style={t.align?.[ci] ? { textAlign: t.align[ci] } : undefined}>
                      {renderInline(cell.tokens, `${key}-h-${ci}`)}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {(t.rows || []).map((row, ri) => (
                  <tr key={`${key}-r-${ri}`}>
                    {row.map((cell, ci) => (
                      <td key={`${key}-r-${ri}-${ci}`} style={t.align?.[ci] ? { textAlign: t.align[ci] } : undefined}>
                        {renderInline(cell.tokens, `${key}-r-${ri}-${ci}`)}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        );
      case "html":
        return null;
      default:
        return t.text ? <p key={key}>{t.text}</p> : null;
    }
  });
}

export function MarkdownView({ content, className = "app-detail-readme" }) {
  const tokens = React.useMemo(() => tokenizeMarkdown(content), [content]);
  if (!tokens.length) return null;
  return <div className={className}>{renderBlocks(tokens, "md")}</div>;
}
