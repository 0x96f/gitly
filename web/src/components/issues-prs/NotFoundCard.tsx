import { AlertCircle } from "lucide-react";
import { buttonVariants } from "~/components/ui";
import { AppLink } from "./AppLink";

export interface NotFoundCardProps {
  title: string;
  description: string;
  backHref: string;
  backLabel: string;
}

export function NotFoundCard({
  title,
  description,
  backHref,
  backLabel,
}: NotFoundCardProps) {
  return (
    <div className="tngl-card px-6 py-12 text-center">
      <div className="mx-auto flex size-10 items-center justify-center rounded-full bg-background-inset text-foreground-muted">
        <AlertCircle className="size-5" />
      </div>
      <h2 className="mt-3 text-base font-semibold text-foreground-default">
        {title}
      </h2>
      <p className="mx-auto mt-1 max-w-md text-[13px] text-foreground-muted">
        {description}
      </p>
      <div className="mt-4">
        <AppLink
          href={backHref}
          className={buttonVariants({ variant: "default", size: "sm" })}
        >
          {backLabel}
        </AppLink>
      </div>
    </div>
  );
}
