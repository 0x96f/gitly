import { ChevronLeft, ChevronRight } from "lucide-react";
import { Button } from "~/components/ui";

export interface PaginationBarProps {
  page: number;
  itemCount: number;
  total: number;
  pageSize?: number;
  onPageChange: (nextPage: number) => void;
  // Set to false to drop the top border, e.g. inside a bordered card.
  bordered?: boolean;
}

export function PaginationBar({
  page,
  itemCount,
  total,
  pageSize = 25,
  onPageChange,
  bordered = true,
}: PaginationBarProps) {
  const effectivePageSize =
    page === 1 && itemCount > 0 && itemCount < total ? itemCount : pageSize;
  const totalPages = Math.max(
    1,
    Math.ceil(total / Math.max(1, effectivePageSize)),
  );

  if (totalPages <= 1 && page <= 1) {
    return null;
  }

  const hasPrev = page > 1;
  const hasNext = page < totalPages;

  return (
    <div
      className={`flex items-center justify-between ${bordered ? "border-t border-border-default " : ""}bg-background-subtle/50 px-3.5 py-2.5 text-xs text-foreground-muted`}
    >
      <span>
        Page{" "}
        <span className="font-mono font-medium text-foreground-default">
          {page}
        </span>{" "}
        of{" "}
        <span className="font-mono font-medium text-foreground-default">
          {totalPages}
        </span>
        <span className="ml-2 text-foreground-subtle">({total} total)</span>
      </span>

      <div className="flex items-center gap-1.5">
        <Button
          size="xs"
          variant="default"
          disabled={!hasPrev}
          onClick={() => onPageChange(Math.max(1, page - 1))}
        >
          <ChevronLeft className="size-3.5" />
          Previous
        </Button>
        <Button
          size="xs"
          variant="default"
          disabled={!hasNext}
          onClick={() => onPageChange(page + 1)}
        >
          Next
          <ChevronRight className="size-3.5" />
        </Button>
      </div>
    </div>
  );
}
