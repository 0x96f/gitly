import { useEffect, useRef, useState } from "react";
import {
  AlertCircle,
  CheckCircle2,
  ChevronDown,
  FileWarning,
  Loader2,
  MessageSquare,
} from "lucide-react";
import { Button, Textarea } from "~/components/ui";
import { ApiError } from "~/lib/api/client";
import type { PRReviewState } from "~/lib/types/pull";

export interface PRReviewPopoverProps {
  onSubmitReview: (input: {
    state: PRReviewState;
    body: string;
  }) => Promise<void>;
  isAuthor?: boolean;
  /** True when approvals are required and the viewer is not an eligible reviewer. */
  approvalsRestricted?: boolean;
}

const REVIEW_OPTIONS: Array<{
  value: PRReviewState;
  label: string;
  description: string;
  icon: typeof MessageSquare;
  accentClass: string;
}> = [
  {
    value: "commented",
    label: "Comment",
    description: "Submit general feedback without explicit approval.",
    icon: MessageSquare,
    accentClass: "text-foreground-muted",
  },
  {
    value: "approved",
    label: "Approve",
    description: "Approve these changes for merging.",
    icon: CheckCircle2,
    accentClass: "text-foreground-success",
  },
  {
    value: "changes_requested",
    label: "Request changes",
    description: "Submit feedback that must be addressed before merging.",
    icon: FileWarning,
    accentClass: "text-foreground-danger",
  },
];

export function PRReviewPopover({
  onSubmitReview,
  isAuthor = false,
  approvalsRestricted = false,
}: PRReviewPopoverProps) {
  const [open, setOpen] = useState(false);
  const [state, setState] = useState<PRReviewState>("commented");
  const [body, setBody] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const containerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;

    const handlePointerDown = (event: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(event.target as Node)
      ) {
        setOpen(false);
      }
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpen(false);
      }
    };

    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [open]);

  const handleSubmit = async () => {
    if (submitting) return;
    if (state === "commented" && !body.trim()) {
      setError(
        "Please include a comment when submitting a comment-only review.",
      );
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      await onSubmitReview({ state, body: body.trim() });
      setBody("");
      setState("commented");
      setOpen(false);
    } catch (err) {
      setError(
        err instanceof ApiError
          ? err.message
          : err instanceof Error
            ? err.message
            : "Failed to submit review",
      );
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div ref={containerRef} className="relative inline-flex">
      <Button
        variant="primary"
        size="sm"
        aria-expanded={open}
        aria-haspopup="dialog"
        onClick={() => setOpen((prev) => !prev)}
      >
        <span>Review changes</span>
        <ChevronDown className="size-3.5" />
      </Button>

      {open ? (
        <div
          role="dialog"
          aria-label="Submit pull request review"
          className="tngl-card absolute right-0 top-full z-40 mt-1.5 w-80 sm:w-96 shadow-xl overflow-hidden"
        >
          <div className="border-b border-border-default bg-background-subtle px-3.5 py-2.5">
            <div className="text-xs font-semibold text-foreground-default">
              Finish your review
            </div>
          </div>

          <div className="space-y-3 p-3.5">
            <Textarea
              rows={4}
              value={body}
              disabled={submitting}
              onChange={(e) => setBody(e.target.value)}
              onKeyDown={(e) => {
                if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
                  e.preventDefault();
                  void handleSubmit();
                }
              }}
              placeholder="Leave a review summary comment (Markdown supported)..."
            />

            <fieldset className="space-y-1.5">
              <legend className="sr-only">Review decision</legend>
              {REVIEW_OPTIONS.map((option) => {
                const Icon = option.icon;
                const checked = state === option.value;
                const disabledOption =
                  (isAuthor || approvalsRestricted) &&
                  (option.value === "approved" ||
                    option.value === "changes_requested");
                return (
                  <label
                    key={option.value}
                    className={[
                      "flex items-start gap-2.5 rounded-md border px-2.5 py-2 transition-colors",
                      disabledOption
                        ? "opacity-50 cursor-not-allowed border-border-subtle bg-background-subtle"
                        : checked
                          ? "border-border-focus bg-background-subtle cursor-pointer"
                          : "border-border-default hover:bg-background-subtle/60 cursor-pointer",
                    ].join(" ")}
                  >
                    <input
                      type="radio"
                      name="pr-review-state"
                      value={option.value}
                      checked={checked}
                      disabled={submitting || disabledOption}
                      onChange={() => setState(option.value)}
                      className="mt-0.5 accent-background-info-emphasis"
                    />
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground-default">
                        <Icon className={`size-3.5 ${option.accentClass}`} />
                        <span>{option.label}</span>
                      </div>
                      <p className="mt-0.5 text-[11px] text-foreground-subtle">
                        {disabledOption
                          ? approvalsRestricted
                            ? "Only eligible reviewers can approve or request changes on this repository."
                            : "Pull request authors cannot approve or request changes on their own PR."
                          : option.description}
                      </p>
                    </div>
                  </label>
                );
              })}
            </fieldset>

            {error ? (
              <div className="flex items-start gap-1.5 rounded-md bg-background-danger-subtle px-2.5 py-1.5 text-xs text-foreground-danger">
                <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                <span>{error}</span>
              </div>
            ) : null}

            <div className="flex items-center justify-end gap-2 pt-1">
              <Button
                size="sm"
                variant="default"
                disabled={submitting}
                onClick={() => setOpen(false)}
              >
                Cancel
              </Button>
              <Button
                size="sm"
                variant="primary"
                disabled={submitting}
                onClick={() => void handleSubmit()}
              >
                {submitting ? (
                  <>
                    <Loader2 className="size-3.5 animate-spin" />
                    <span>Submitting…</span>
                  </>
                ) : (
                  "Submit review"
                )}
              </Button>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}
