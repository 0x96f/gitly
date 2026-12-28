import { useLexicalComposerContext } from "@lexical/react/LexicalComposerContext";
import {
  $createCodeNode,
  $isCodeNode,
} from "@lexical/code";
import { $isLinkNode, TOGGLE_LINK_COMMAND } from "@lexical/link";
import {
  $isListNode,
  INSERT_CHECK_LIST_COMMAND,
  INSERT_ORDERED_LIST_COMMAND,
  INSERT_UNORDERED_LIST_COMMAND,
  REMOVE_LIST_COMMAND,
} from "@lexical/list";
import {
  $createHeadingNode,
  $createQuoteNode,
  $isHeadingNode,
  $isQuoteNode,
} from "@lexical/rich-text";
import { $findMatchingParent, mergeRegister } from "@lexical/utils";
import {
  $createParagraphNode,
  $getRoot,
  $getSelection,
  $insertNodes,
  $isRangeSelection,
  CAN_REDO_COMMAND,
  CAN_UNDO_COMMAND,
  COMMAND_PRIORITY_CRITICAL,
  FORMAT_TEXT_COMMAND,
  REDO_COMMAND,
  SELECTION_CHANGE_COMMAND,
  UNDO_COMMAND,
  type ElementNode,
  type TextFormatType,
} from "lexical";
import {
  AlertCircle,
  Bold,
  CheckSquare,
  Code,
  Code2,
  Heading1,
  Heading2,
  Heading3,
  Image as ImageIcon,
  Italic,
  Link as LinkIcon,
  List,
  ListOrdered,
  Pilcrow,
  Quote,
  Redo2,
  Strikethrough,
  Undo2,
  type LucideIcon,
} from "lucide-react";
import { useCallback, useEffect, useState, type FormEvent } from "react";
import { $createImageNode } from "./ImageNode";
import { isHttpsUrl } from "./ImageNode";
import { isSafeLinkUrl } from "./transformers";

type BlockType =
  | "paragraph"
  | "h1"
  | "h2"
  | "h3"
  | "bullet"
  | "number"
  | "check"
  | "quote"
  | "code";

interface ToolbarState {
  block: BlockType;
  bold: boolean;
  italic: boolean;
  strikethrough: boolean;
  code: boolean;
  link: boolean;
  canUndo: boolean;
  canRedo: boolean;
}

const INITIAL_STATE: ToolbarState = {
  block: "paragraph",
  bold: false,
  italic: false,
  strikethrough: false,
  code: false,
  link: false,
  canUndo: false,
  canRedo: false,
};

type Panel = "link" | "image" | null;

function ToolbarButton({
  icon: Icon,
  label,
  active = false,
  disabled = false,
  onClick,
}: {
  icon: LucideIcon;
  label: string;
  active?: boolean;
  disabled?: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      aria-pressed={active}
      disabled={disabled}
      // Keep the editor selection when the button is pressed.
      onMouseDown={(e) => e.preventDefault()}
      onClick={onClick}
      className={[
        "inline-flex size-7 shrink-0 items-center justify-center rounded transition-colors cursor-pointer disabled:cursor-not-allowed disabled:opacity-40",
        active
          ? "bg-background-inset text-foreground-default"
          : "text-foreground-muted hover:bg-background-inset hover:text-foreground-default",
      ].join(" ")}
    >
      <Icon className="size-4" />
    </button>
  );
}

function Divider() {
  return <span aria-hidden className="mx-1 h-4 w-px bg-border-default" />;
}

const inputClass =
  "h-7 min-w-0 flex-1 rounded-md border border-border-default bg-background-default px-2 text-xs text-foreground-default placeholder:text-foreground-placeholder focus:border-border-focus focus:outline-none";

export function Toolbar() {
  const [editor] = useLexicalComposerContext();
  const [state, setState] = useState<ToolbarState>(INITIAL_STATE);
  const [panel, setPanel] = useState<Panel>(null);
  const [url, setUrl] = useState("");
  const [alt, setAlt] = useState("");
  const [panelError, setPanelError] = useState<string | null>(null);

  const readSelection = useCallback(() => {
    const selection = $getSelection();
    if (!$isRangeSelection(selection)) return;
    const anchor = selection.anchor.getNode();
    const top = anchor.getTopLevelElementOrThrow();
    let block: BlockType = "paragraph";
    if ($isHeadingNode(top)) {
      // Lexical also has h4 to h6, which the toolbar shows as plain text.
      block = top.getTag() as BlockType;
    } else if ($isListNode(top)) {
      const type = top.getListType();
      block = type === "number" ? "number" : type === "check" ? "check" : "bullet";
    } else if ($isQuoteNode(top)) {
      block = "quote";
    } else if ($isCodeNode(top)) {
      block = "code";
    }
    const link = $findMatchingParent(anchor, $isLinkNode) !== null;
    setState((prev) => ({
      ...prev,
      block,
      bold: selection.hasFormat("bold"),
      italic: selection.hasFormat("italic"),
      strikethrough: selection.hasFormat("strikethrough"),
      code: selection.hasFormat("code"),
      link,
    }));
  }, []);

  useEffect(() => {
    return mergeRegister(
      editor.registerUpdateListener(({ editorState }) => {
        editorState.read(readSelection);
      }),
      editor.registerCommand(
        SELECTION_CHANGE_COMMAND,
        () => {
          readSelection();
          return false;
        },
        COMMAND_PRIORITY_CRITICAL,
      ),
      editor.registerCommand(
        CAN_UNDO_COMMAND,
        (canUndo) => {
          setState((prev) => ({ ...prev, canUndo }));
          return false;
        },
        COMMAND_PRIORITY_CRITICAL,
      ),
      editor.registerCommand(
        CAN_REDO_COMMAND,
        (canRedo) => {
          setState((prev) => ({ ...prev, canRedo }));
          return false;
        },
        COMMAND_PRIORITY_CRITICAL,
      ),
    );
  }, [editor, readSelection]);

  const format = (type: TextFormatType) =>
    editor.dispatchCommand(FORMAT_TEXT_COMMAND, type);

  // Replaces the top-level block holding the selection, keeping its children.
  // Lists are left to the list commands, so the swap is skipped for them.
  const setBlock = (make: () => ElementNode, current: BlockType, key: BlockType) => {
    editor.update(() => {
      const selection = $getSelection();
      if (!$isRangeSelection(selection)) return;
      const top = selection.anchor.getNode().getTopLevelElementOrThrow();
      if ($isListNode(top)) return;
      top.replace(current === key ? $createParagraphNode() : make(), true);
    });
  };

  const toggleList = (
    type: "bullet" | "number" | "check",
    command:
      | typeof INSERT_UNORDERED_LIST_COMMAND
      | typeof INSERT_ORDERED_LIST_COMMAND
      | typeof INSERT_CHECK_LIST_COMMAND,
  ) => {
    editor.dispatchCommand(
      state.block === type ? REMOVE_LIST_COMMAND : command,
      undefined,
    );
  };

  const heading = (tag: "h1" | "h2" | "h3") =>
    setBlock(() => $createHeadingNode(tag), state.block, tag);

  const openPanel = (next: Exclude<Panel, null>) => {
    if (panel === next) {
      setPanel(null);
      return;
    }
    setPanel(next);
    setUrl("");
    setAlt("");
    setPanelError(null);
  };

  const closePanel = () => {
    setPanel(null);
    setPanelError(null);
    editor.focus();
  };

  const submitLink = (e: FormEvent) => {
    e.preventDefault();
    const value = url.trim();
    if (value === "") {
      editor.dispatchCommand(TOGGLE_LINK_COMMAND, null);
      closePanel();
      return;
    }
    if (!isSafeLinkUrl(value)) {
      setPanelError("Links must start with http://, https:// or mailto:.");
      return;
    }
    editor.dispatchCommand(TOGGLE_LINK_COMMAND, value);
    closePanel();
  };

  const submitImage = (e: FormEvent) => {
    e.preventDefault();
    const value = url.trim();
    if (!value.startsWith("https://") || !isHttpsUrl(value)) {
      setPanelError("Image URLs must start with https://.");
      return;
    }
    editor.update(() => {
      const node = $createImageNode(value, alt.trim().replace(/[[\]\n]/g, " "));
      const selection = $getSelection();
      if ($isRangeSelection(selection)) {
        $insertNodes([node]);
      } else {
        const paragraph = $createParagraphNode();
        paragraph.append(node);
        $getRoot().append(paragraph);
      }
    });
    closePanel();
  };

  const b = state.block;

  return (
    <div className="border-b border-border-default bg-background-subtle">
      <div
        role="toolbar"
        aria-label="Formatting"
        className="flex flex-wrap items-center gap-0.5 px-2 py-1"
      >
        <ToolbarButton icon={Pilcrow} label="Paragraph" active={b === "paragraph"} onClick={() => setBlock(() => $createParagraphNode(), b, "paragraph")} />
        <ToolbarButton icon={Heading1} label="Heading 1" active={b === "h1"} onClick={() => heading("h1")} />
        <ToolbarButton icon={Heading2} label="Heading 2" active={b === "h2"} onClick={() => heading("h2")} />
        <ToolbarButton icon={Heading3} label="Heading 3" active={b === "h3"} onClick={() => heading("h3")} />
        <Divider />
        <ToolbarButton icon={Bold} label="Bold" active={state.bold} onClick={() => format("bold")} />
        <ToolbarButton icon={Italic} label="Italic" active={state.italic} onClick={() => format("italic")} />
        <ToolbarButton icon={Strikethrough} label="Strikethrough" active={state.strikethrough} onClick={() => format("strikethrough")} />
        <ToolbarButton icon={Code} label="Inline code" active={state.code} onClick={() => format("code")} />
        <ToolbarButton icon={LinkIcon} label="Link" active={state.link || panel === "link"} onClick={() => openPanel("link")} />
        <Divider />
        <ToolbarButton icon={List} label="Bulleted list" active={b === "bullet"} onClick={() => toggleList("bullet", INSERT_UNORDERED_LIST_COMMAND)} />
        <ToolbarButton icon={ListOrdered} label="Numbered list" active={b === "number"} onClick={() => toggleList("number", INSERT_ORDERED_LIST_COMMAND)} />
        <ToolbarButton icon={CheckSquare} label="Check list" active={b === "check"} onClick={() => toggleList("check", INSERT_CHECK_LIST_COMMAND)} />
        <ToolbarButton icon={Quote} label="Quote" active={b === "quote"} onClick={() => setBlock(() => $createQuoteNode(), b, "quote")} />
        <ToolbarButton icon={Code2} label="Code block" active={b === "code"} onClick={() => setBlock(() => $createCodeNode(), b, "code")} />
        <ToolbarButton icon={ImageIcon} label="Image" active={panel === "image"} onClick={() => openPanel("image")} />
        <Divider />
        <ToolbarButton icon={Undo2} label="Undo" disabled={!state.canUndo} onClick={() => editor.dispatchCommand(UNDO_COMMAND, undefined)} />
        <ToolbarButton icon={Redo2} label="Redo" disabled={!state.canRedo} onClick={() => editor.dispatchCommand(REDO_COMMAND, undefined)} />
      </div>

      {panel ? (
        <form
          onSubmit={panel === "link" ? submitLink : submitImage}
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.stopPropagation();
              closePanel();
            }
          }}
          className="space-y-1.5 border-t border-border-subtle px-2 py-1.5"
        >
          <div className="flex flex-wrap items-center gap-1.5">
            <input
              autoFocus
              type="text"
              inputMode="url"
              value={url}
              onChange={(e) => {
                setUrl(e.target.value);
                setPanelError(null);
              }}
              placeholder={panel === "link" ? "https://example.com (empty removes link)" : "https://example.com/image.png"}
              aria-label={panel === "link" ? "Link URL" : "Image URL"}
              className={inputClass}
            />
            {panel === "image" ? (
              <input
                type="text"
                value={alt}
                onChange={(e) => setAlt(e.target.value)}
                placeholder="Alt text"
                aria-label="Image alt text"
                className={inputClass}
              />
            ) : null}
            <button
              type="submit"
              className="h-7 rounded-md border border-border-default bg-background-default px-2.5 text-xs text-foreground-default hover:bg-background-inset cursor-pointer"
            >
              {panel === "link" ? "Apply" : "Insert"}
            </button>
            <button
              type="button"
              onClick={closePanel}
              className="h-7 rounded-md px-2 text-xs text-foreground-muted hover:bg-background-inset cursor-pointer"
            >
              Close
            </button>
          </div>
          {panelError ? (
            <div
              role="status"
              className="flex items-center gap-1.5 text-xs text-foreground-danger"
            >
              <AlertCircle className="size-3.5 shrink-0" />
              <span>{panelError}</span>
            </div>
          ) : null}
        </form>
      ) : null}
    </div>
  );
}
