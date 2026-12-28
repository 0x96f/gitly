import type { UploadedAttachment } from "../types/api";
import { apiFetch, encodeSeg } from "./client";

export const attachments = {
  upload(owner: string, repo: string, file: File) {
    const formData = new FormData();
    formData.append("file", file);
    return apiFetch<UploadedAttachment>(
      `/repos/${encodeSeg(owner)}/${encodeSeg(repo)}/attachments`,
      {
        method: "POST",
        body: formData,
      },
    );
  },
  url(id: string | number): string {
    return `/api/v1/attachments/${encodeSeg(String(id))}`;
  },
};
