import { useLexicalComposerContext } from "@lexical/react/LexicalComposerContext";
import { useLexicalNodeSelection } from "@lexical/react/useLexicalNodeSelection";
import {
  $applyNodeReplacement,
  $getNodeByKey,
  $getSelection,
  $isNodeSelection,
  COMMAND_PRIORITY_LOW,
  CLICK_COMMAND,
  DecoratorNode,
  KEY_BACKSPACE_COMMAND,
  KEY_DELETE_COMMAND,
  type DOMConversionMap,
  type DOMConversionOutput,
  type DOMExportOutput,
  type LexicalNode,
  type NodeKey,
  type SerializedLexicalNode,
  type Spread,
} from "lexical";
import { mergeRegister } from "@lexical/utils";
import { useEffect, type JSX } from "react";

export type SerializedImageNode = Spread<
  { src: string; alt: string },
  SerializedLexicalNode
>;

export function isHttpsUrl(value: string): boolean {
  try {
    return new URL(value).protocol === "https:";
  } catch {
    return false;
  }
}

function ImageComponent({
  src,
  alt,
  nodeKey,
}: {
  src: string;
  alt: string;
  nodeKey: NodeKey;
}) {
  const [editor] = useLexicalComposerContext();
  const [selected, setSelected, clearSelection] =
    useLexicalNodeSelection(nodeKey);

  useEffect(() => {
    // Delete the image when it is the selected node and Backspace/Delete is hit.
    const onDelete = (event: KeyboardEvent) => {
      const selection = $getSelection();
      if (!selected || !$isNodeSelection(selection)) return false;
      event.preventDefault();
      $getNodeByKey(nodeKey)?.remove();
      return true;
    };
    return mergeRegister(
      editor.registerCommand(
        CLICK_COMMAND,
        (event: MouseEvent) => {
          const el = editor.getElementByKey(nodeKey);
          if (el && event.target === el) {
            if (!event.shiftKey) clearSelection();
            setSelected(true);
            return true;
          }
          return false;
        },
        COMMAND_PRIORITY_LOW,
      ),
      editor.registerCommand(
        KEY_DELETE_COMMAND,
        onDelete,
        COMMAND_PRIORITY_LOW,
      ),
      editor.registerCommand(
        KEY_BACKSPACE_COMMAND,
        onDelete,
        COMMAND_PRIORITY_LOW,
      ),
    );
  }, [editor, nodeKey, selected, setSelected, clearSelection]);

  // Never render a non-https source, whatever the node holds.
  if (!isHttpsUrl(src)) return null;

  return (
    <img
      src={src}
      alt={alt}
      draggable={false}
      className={selected ? "profile-readme-image-selected" : undefined}
      style={{ maxWidth: "100%" }}
    />
  );
}

// An inline image. Only https sources are created by the editor UI, but the
// node keeps whatever source it was given because importJSON must return an
// ImageNode. A non-https source renders nothing and exports no Markdown.
export class ImageNode extends DecoratorNode<JSX.Element> {
  __src: string;
  __alt: string;

  static getType(): string {
    return "image";
  }

  static clone(node: ImageNode): ImageNode {
    return new ImageNode(node.__src, node.__alt, node.__key);
  }

  static importJSON(serialized: SerializedImageNode): ImageNode {
    return $createImageNode(serialized.src, serialized.alt);
  }

  static importDOM(): DOMConversionMap | null {
    return {
      img: () => ({
        conversion: (el: HTMLElement): DOMConversionOutput | null => {
          const src = el.getAttribute("src");
          if (!src || !isHttpsUrl(src)) return null;
          return {
            node: $createImageNode(src, el.getAttribute("alt") ?? ""),
          };
        },
        priority: 0,
      }),
    };
  }

  constructor(src: string, alt: string, key?: NodeKey) {
    super(key);
    this.__src = src;
    this.__alt = alt;
  }

  exportJSON(): SerializedImageNode {
    return {
      ...super.exportJSON(),
      type: "image",
      version: 1,
      src: this.__src,
      alt: this.__alt,
    };
  }

  exportDOM(): DOMExportOutput {
    const img = document.createElement("img");
    img.setAttribute("src", this.__src);
    img.setAttribute("alt", this.__alt);
    return { element: img };
  }

  createDOM(): HTMLElement {
    const span = document.createElement("span");
    span.style.display = "inline-block";
    span.style.maxWidth = "100%";
    return span;
  }

  updateDOM(): false {
    return false;
  }

  getSrc(): string {
    return this.__src;
  }

  getAlt(): string {
    return this.__alt;
  }

  getTextContent(): string {
    if (!isHttpsUrl(this.__src)) return "";
    return `![${this.__alt}](${this.__src})`;
  }

  isInline(): boolean {
    return true;
  }

  decorate(): JSX.Element {
    return (
      <ImageComponent src={this.__src} alt={this.__alt} nodeKey={this.__key} />
    );
  }
}

export function $createImageNode(src: string, alt: string): ImageNode {
  return $applyNodeReplacement(new ImageNode(src, alt));
}

export function $isImageNode(
  node: LexicalNode | null | undefined,
): node is ImageNode {
  return node instanceof ImageNode;
}
