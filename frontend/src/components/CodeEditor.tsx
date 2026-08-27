/**
 * The Python editor.
 *
 * CodeMirror rather than a textarea because the language is Python: a Tab key
 * that inserts a literal tab, or an Enter that returns to column zero, turns
 * every edit into an IndentationError. Indentation is syntax here, so the
 * editor has to understand it.
 */

import { useEffect, useRef } from "react";
import { python } from "@codemirror/lang-python";
import { EditorState } from "@codemirror/state";
import { EditorView, keymap, lineNumbers, highlightActiveLine } from "@codemirror/view";
import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { bracketMatching, indentUnit, syntaxHighlighting, HighlightStyle } from "@codemirror/language";
import { tags } from "@lezer/highlight";

// The site's palette, so the editor does not read as a widget bolted on.
const highlight = HighlightStyle.define([
  { tag: tags.keyword, color: "#d9a441" },
  { tag: tags.controlKeyword, color: "#d9a441" },
  { tag: [tags.string, tags.special(tags.string)], color: "#56b98a" },
  { tag: tags.comment, color: "#6f6659", fontStyle: "italic" },
  { tag: [tags.number, tags.bool, tags.null], color: "#6f9dd4" },
  { tag: [tags.function(tags.variableName), tags.definition(tags.variableName)], color: "#ece7de" },
  { tag: tags.definition(tags.propertyName), color: "#ece7de" },
  { tag: tags.className, color: "#f0bd5c" },
  { tag: tags.operator, color: "#8d8578" },
  { tag: tags.propertyName, color: "#b8b0a2" },
]);

const theme = EditorView.theme(
  {
    "&": {
      color: "#ece7de",
      backgroundColor: "transparent",
      fontSize: "12.5px",
      height: "100%",
    },
    ".cm-content": {
      fontFamily: "var(--mono)",
      padding: "12px 0",
      caretColor: "#d9a441",
    },
    ".cm-gutters": {
      backgroundColor: "transparent",
      color: "#4d463c",
      border: "none",
      paddingRight: "6px",
    },
    ".cm-activeLine": { backgroundColor: "rgba(255,255,255,0.018)" },
    ".cm-activeLineGutter": { backgroundColor: "transparent", color: "#7d7669" },
    "&.cm-focused": { outline: "none" },
    ".cm-cursor": { borderLeftColor: "#d9a441" },
    "&.cm-focused .cm-selectionBackground, .cm-selectionBackground, ::selection": {
      backgroundColor: "rgba(217,164,65,0.18)",
    },
    ".cm-scroller": { overflow: "auto", lineHeight: "1.55" },
    ".cm-matchingBracket": {
      backgroundColor: "rgba(217,164,65,0.18)",
      color: "inherit",
      outline: "none",
    },
  },
  { dark: true },
);

export function CodeEditor({
  value,
  onChange,
  readOnly = false,
}: {
  value: string;
  onChange?: (next: string) => void;
  readOnly?: boolean;
}) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  // Held in a ref so changing the handler does not tear down the editor and
  // lose the cursor.
  const emit = useRef(onChange);
  emit.current = onChange;

  useEffect(() => {
    if (!host.current) return;

    const editor = new EditorView({
      state: EditorState.create({
        doc: value,
        extensions: [
          lineNumbers(),
          history(),
          bracketMatching(),
          highlightActiveLine(),
          python(),
          syntaxHighlighting(highlight),
          indentUnit.of("    "),
          // indentWithTab last so Tab indents rather than moving focus. That
          // traps keyboard navigation, which is why Escape-then-Tab still
          // leaves: CodeMirror handles that for us.
          keymap.of([...defaultKeymap, ...historyKeymap, indentWithTab]),
          theme,
          EditorView.lineWrapping,
          EditorState.readOnly.of(readOnly),
          EditorView.updateListener.of((update) => {
            if (update.docChanged) emit.current?.(update.state.doc.toString());
          }),
        ],
      }),
      parent: host.current,
    });
    view.current = editor;
    return () => {
      editor.destroy();
      view.current = null;
    };
    // Built once. Later value changes are dispatched below, so that typing does
    // not rebuild the editor on every keystroke.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [readOnly]);

  // Accept a new document from outside — generation finishing, or a version
  // being restored — without disturbing a user who is mid-edit.
  useEffect(() => {
    const editor = view.current;
    if (!editor) return;
    const current = editor.state.doc.toString();
    if (current === value) return;
    editor.dispatch({
      changes: { from: 0, to: current.length, insert: value },
    });
  }, [value]);

  return <div ref={host} style={{ height: "100%", overflow: "hidden" }} />;
}
