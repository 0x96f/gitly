import { createServerFn } from "@tanstack/react-start";
import { DEFAULT_INSTANCE } from "./instance";
import type { InstanceInfo } from "./types/instance";

const MAX_NAME = 64;
const MAX_DESCRIPTION = 200;

// Control (Cc) and format (Cf) characters, plus the line and paragraph
// separators. The backend rejects the same set.
const BAD_CHARS = /[\p{Cc}\p{Cf}\u2028\u2029]/u;

/**
 * Reads one branding value. It trims, treats empty as unset, and falls back
 * to the default with one warning when the value breaks the backend's rules.
 */
function readBrandVar(
  name: string,
  raw: string | undefined,
  fallback: string,
  maxLength: number,
): string {
  const value = (raw ?? "").trim();
  if (value === "") return fallback;
  if (BAD_CHARS.test(value) || [...value].length > maxLength) {
    console.warn(
      `${name} is invalid (control or format characters, or over ${maxLength} characters). Using the default.`,
    );
    return fallback;
  }
  return value;
}

let cached: InstanceInfo | undefined;

/**
 * Instance name and tagline from GITLY_INSTANCE_NAME and
 * GITLY_INSTANCE_DESCRIPTION, the same variables the backend reads. The env is
 * static, so this is computed once. process.env is only read inside the
 * handler, which the client build strips.
 */
export const getInstanceFn = createServerFn({ method: "GET" }).handler(
  async (): Promise<InstanceInfo> => {
    if (!cached) {
      cached = {
        name: readBrandVar(
          "GITLY_INSTANCE_NAME",
          process.env.GITLY_INSTANCE_NAME,
          DEFAULT_INSTANCE.name,
          MAX_NAME,
        ),
        description: readBrandVar(
          "GITLY_INSTANCE_DESCRIPTION",
          process.env.GITLY_INSTANCE_DESCRIPTION,
          DEFAULT_INSTANCE.description,
          MAX_DESCRIPTION,
        ),
      };
    }
    return cached;
  },
);
