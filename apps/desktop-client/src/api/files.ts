import type { FileAsset } from "../types";
import type { DesktopApiClient } from "./client";

export interface UploadMetadata {
  owner_type: "answer_page" | "submission" | "generic";
  owner_id?: string;
  exam_id?: string;
  submission_id?: string;
}

export function uploadFileWithProgress(
  client: DesktopApiClient,
  file: File,
  metadata: UploadMetadata,
  onProgress: (percent: number) => void
) {
  const body = new FormData();
  body.set("file", file);
  body.set("owner_type", metadata.owner_type);
  if (metadata.owner_id) {
    body.set("owner_id", metadata.owner_id);
  }
  if (metadata.exam_id) {
    body.set("exam_id", metadata.exam_id);
  }
  if (metadata.submission_id) {
    body.set("submission_id", metadata.submission_id);
  }
  return client.upload<{ file: FileAsset }>("/api/v1/files", body, onProgress);
}

export async function downloadFileBlob(client: DesktopApiClient, fileId: string) {
  return client.requestBlob(`/api/v1/files/${encodeURIComponent(fileId)}/download`);
}
