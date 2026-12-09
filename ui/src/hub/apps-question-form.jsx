import React from "react";

const MAX_FILE_BYTES = 32 * 1024;

function renderInlineMarkdown(text) {
  const parts = [];
  const regex = /(\*\*[^*]+\*\*|`[^`]+`)/g;
  let lastIndex = 0;
  let match;
  let key = 0;
  while ((match = regex.exec(text)) !== null) {
    if (match.index > lastIndex) {
      parts.push(text.slice(lastIndex, match.index));
    }
    const token = match[0];
    if (token.startsWith("**") && token.endsWith("**")) {
      parts.push(<strong key={`b-${key++}`}>{token.slice(2, -2)}</strong>);
    } else if (token.startsWith("`") && token.endsWith("`")) {
      parts.push(<code key={`c-${key++}`}>{token.slice(1, -1)}</code>);
    }
    lastIndex = match.index + token.length;
  }
  if (lastIndex < text.length) {
    parts.push(text.slice(lastIndex));
  }
  return parts.length > 0 ? parts : text;
}

export function QuestionMarkdown({ content }) {
  if (!content || typeof content !== "string") return null;
  const lines = content.replace(/\r\n/g, "\n").split("\n");
  const blocks = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (line.trim().startsWith("```")) {
      const codeLines = [];
      i += 1;
      while (i < lines.length && !lines[i].trim().startsWith("```")) {
        codeLines.push(lines[i]);
        i += 1;
      }
      i += 1;
      blocks.push(
        <pre key={`pre-${blocks.length}`} className="app-question-code">
          <code>{codeLines.join("\n")}</code>
        </pre>,
      );
      continue;
    }
    if (!line.trim()) {
      i += 1;
      continue;
    }
    if (line.startsWith("### ")) {
      blocks.push(<h5 key={`h5-${blocks.length}`}>{renderInlineMarkdown(line.slice(4))}</h5>);
      i += 1;
      continue;
    }
    if (line.startsWith("## ")) {
      blocks.push(<h4 key={`h4-${blocks.length}`}>{renderInlineMarkdown(line.slice(3))}</h4>);
      i += 1;
      continue;
    }
    if (line.startsWith("# ")) {
      blocks.push(<h3 key={`h3-${blocks.length}`}>{renderInlineMarkdown(line.slice(2))}</h3>);
      i += 1;
      continue;
    }
    if (line.startsWith("> ")) {
      blocks.push(
        <blockquote key={`bq-${blocks.length}`} className="field-help">
          {renderInlineMarkdown(line.slice(2))}
        </blockquote>,
      );
      i += 1;
      continue;
    }
    if (/^[-*]\s+/.test(line)) {
      const items = [];
      while (i < lines.length && /^[-*]\s+/.test(lines[i])) {
        items.push(<li key={`li-${items.length}`}>{renderInlineMarkdown(lines[i].replace(/^[-*]\s+/, ""))}</li>);
        i += 1;
      }
      blocks.push(<ul key={`ul-${blocks.length}`}>{items}</ul>);
      continue;
    }
    if (/^\d+\.\s+/.test(line)) {
      const items = [];
      while (i < lines.length && /^\d+\.\s+/.test(lines[i])) {
        items.push(<li key={`oli-${items.length}`}>{renderInlineMarkdown(lines[i].replace(/^\d+\.\s+/, ""))}</li>);
        i += 1;
      }
      blocks.push(<ol key={`ol-${blocks.length}`}>{items}</ol>);
      continue;
    }
    blocks.push(<p key={`p-${blocks.length}`}>{renderInlineMarkdown(line)}</p>);
    i += 1;
  }
  return <div className="app-question-markdown">{blocks}</div>;
}

export function buildInitialFieldValues(fields) {
  const initial = {};
  for (const field of fields || []) {
    if (!field || !field.name) continue;
    if (field.default !== undefined && field.default !== null) {
      initial[field.name] = field.default;
    } else if (field.type === "checkbox") {
      initial[field.name] = false;
    } else if (field.type === "file") {
      initial[field.name] = null;
    } else {
      initial[field.name] = "";
    }
  }
  return initial;
}

export function validateRequiredFields(fields, values) {
  const missing = [];
  for (const field of fields || []) {
    if (!field || !field.required) continue;
    const val = values?.[field.name];
    if (field.type === "checkbox") {
      if (val !== true) missing.push(field.label || field.name);
    } else if (field.type === "file") {
      if (!val || !val.name) missing.push(field.label || field.name);
    } else if (String(val ?? "").trim() === "") {
      missing.push(field.label || field.name);
    }
  }
  return missing;
}

export function formatQuestionSubmission({ option, fields, values, text }) {
  if (Array.isArray(fields) && fields.length > 0) {
    const encoded = JSON.stringify({
      option: option ?? "",
      fields: values || {},
      text: text ?? "",
    });
    if (new TextEncoder().encode(encoded).length > 240 * 1024) {
      throw new Error("提交内容超过大小限制（240 KB），请缩减文本或上传更小的文件");
    }
    return encoded;
  }
  if (option !== undefined && option !== null && option !== "") {
    return String(option);
  }
  return String(text ?? "");
}

export function QuestionFieldsForm({ questionId, fields, values, onChange, disabled, tr }) {
  if (!Array.isArray(fields) || fields.length === 0) return null;

  const updateField = (name, value) => {
    onChange(prev => ({ ...prev, [name]: value }));
  };

  const handleFileChange = async (field, event) => {
    const file = event.target.files?.[0];
    if (!file) {
      updateField(field.name, null);
      return;
    }
    const slice = file.slice(0, MAX_FILE_BYTES);
    let text = "";
    try {
      text = await slice.text();
    } catch {
      text = "";
    }
    updateField(field.name, {
      name: file.name,
      size: file.size,
      type: file.type || "application/octet-stream",
      truncated: file.size > MAX_FILE_BYTES,
      text,
    });
  };

  return (
    <div className="app-question-fields">
      {fields.map(field => {
        const inputId = `app-q-${questionId}-${field.name}`;
        const labelText = tr(field.label || field.name);
        const val = values?.[field.name];

        if (field.type === "checkbox") {
          return (
            <div key={field.name} className="hub-field">
              <label className="hub-checkbox" htmlFor={inputId}>
                <input
                  id={inputId}
                  type="checkbox"
                  disabled={disabled}
                  checked={Boolean(val)}
                  onChange={e => updateField(field.name, e.target.checked)}
                />
                <span>
                  {labelText}
                  {field.required ? " *" : ""}
                </span>
              </label>
            </div>
          );
        }

        if (field.type === "radio") {
          return (
            <div key={field.name} className="hub-field">
              <span className="hub-field-label">
                {labelText}
                {field.required ? " *" : ""}
              </span>
              <div className="app-question-radio-group" role="radiogroup" aria-label={labelText}>
                {(field.options || []).map(opt => (
                  <label key={opt.value} className="hub-checkbox">
                    <input
                      type="radio"
                      name={inputId}
                      value={opt.value}
                      disabled={disabled}
                      checked={val === opt.value}
                      onChange={() => updateField(field.name, opt.value)}
                    />
                    <span>{tr(opt.label)}</span>
                  </label>
                ))}
              </div>
            </div>
          );
        }

        if (field.type === "select") {
          return (
            <div key={field.name} className="hub-field">
              <label htmlFor={inputId}>
                {labelText}
                {field.required ? " *" : ""}
              </label>
              <select
                id={inputId}
                disabled={disabled}
                value={String(val ?? "")}
                onChange={e => updateField(field.name, e.target.value)}
              >
                <option value="">{tr("请选择")}</option>
                {(field.options || []).map(opt => (
                  <option key={opt.value} value={opt.value}>
                    {tr(opt.label)}
                  </option>
                ))}
              </select>
            </div>
          );
        }

        if (field.type === "textarea") {
          return (
            <div key={field.name} className="hub-field">
              <label htmlFor={inputId}>
                {labelText}
                {field.required ? " *" : ""}
              </label>
              <textarea
                id={inputId}
                rows={3}
                disabled={disabled}
                placeholder={field.placeholder ? tr(field.placeholder) : ""}
                value={String(val ?? "")}
                onChange={e => updateField(field.name, e.target.value)}
              />
            </div>
          );
        }

        if (field.type === "file") {
          return (
            <div key={field.name} className="hub-field">
              <label htmlFor={inputId}>
                {labelText}
                {field.required ? " *" : ""}
              </label>
              <input
                id={inputId}
                type="file"
                disabled={disabled}
                onChange={e => void handleFileChange(field, e)}
              />
              {val?.name && (
                <p className="field-help">
                  {val.name} ({val.size} B{val.truncated ? ", truncated 32KB" : ""})
                </p>
              )}
            </div>
          );
        }

        return (
          <div key={field.name} className="hub-field">
            <label htmlFor={inputId}>
              {labelText}
              {field.required ? " *" : ""}
            </label>
            <input
              id={inputId}
              type="text"
              disabled={disabled}
              placeholder={field.placeholder ? tr(field.placeholder) : ""}
              value={String(val ?? "")}
              onChange={e => updateField(field.name, e.target.value)}
            />
          </div>
        );
      })}
    </div>
  );
}
