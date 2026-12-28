export type IssueStatusFilter = "open" | "closed" | "all";
export type PullStatusFilter = "open" | "merged" | "closed" | "all";

/**
 * Split a Tangled-style query string into tokens while respecting quoted values
 * such as `label:"good first issue"`.
 */
export function tokenizeQuery(query: string): string[] {
  const tokens: string[] = [];
  let current = "";
  let inQuotes = false;

  for (let i = 0; i < query.length; i++) {
    const ch = query[i];
    if (ch === '"') {
      inQuotes = !inQuotes;
      current += ch;
    } else if (!inQuotes && /\s/.test(ch)) {
      if (current.length > 0) {
        tokens.push(current);
        current = "";
      }
    } else {
      current += ch;
    }
  }

  if (current.length > 0) {
    tokens.push(current);
  }

  return tokens;
}

function formatFilterValue(value: string): string {
  return /\s/.test(value) ? `"${value.replace(/"/g, '\\"')}"` : value;
}

export function getActiveStatusFromQuery<T extends string>(
  query: string,
  allowed: readonly T[],
): T | "all" {
  const tokens = tokenizeQuery(query);
  let found: T | "all" = "all";
  for (const token of tokens) {
    const lower = token.toLowerCase();
    if (lower.startsWith("is:")) {
      const val = lower.slice(3);
      const match = allowed.find((a) => a === val);
      if (match !== undefined) {
        found = match;
      }
    }
  }
  return found;
}

export function setStatusInQuery(query: string, status: string | null): string {
  const tokens = tokenizeQuery(query).filter((token) => {
    const lower = token.toLowerCase();
    return (
      lower !== "is:open" && lower !== "is:closed" && lower !== "is:merged"
    );
  });

  if (status) {
    return [`is:${status}`, ...tokens].join(" ");
  }
  return tokens.join(" ");
}

export function toggleLabelInQuery(query: string, labelName: string): string {
  const target = `label:${formatFilterValue(labelName)}`;
  const targetLower = target.toLowerCase();
  const rawMatchLower = `label:${labelName.toLowerCase()}`;
  const tokens = tokenizeQuery(query);

  const exists = tokens.some((t) => {
    const lower = t.toLowerCase();
    return lower === targetLower || lower === rawMatchLower;
  });

  if (exists) {
    return tokens
      .filter((t) => {
        const lower = t.toLowerCase();
        return lower !== targetLower && lower !== rawMatchLower;
      })
      .join(" ");
  }

  return [...tokens, target].join(" ");
}

export function toggleAssigneeInQuery(query: string, username: string): string {
  const target = `assignee:${username}`;
  const targetLower = target.toLowerCase();
  const tokens = tokenizeQuery(query);

  const exists = tokens.some((t) => t.toLowerCase() === targetLower);
  if (exists) {
    return tokens.filter((t) => t.toLowerCase() !== targetLower).join(" ");
  }
  return [...tokens, target].join(" ");
}

export function hasLabelInQuery(query: string, labelName: string): boolean {
  const targetLower = `label:${formatFilterValue(labelName)}`.toLowerCase();
  const rawMatchLower = `label:${labelName.toLowerCase()}`;
  return tokenizeQuery(query).some((t) => {
    const lower = t.toLowerCase();
    return lower === targetLower || lower === rawMatchLower;
  });
}
