import type { ApiBlobResponse } from "@edugrade/sdk";
import { apiClient } from "./client";

export interface FileAsset {
  id: string;
  tenant_id: string;
  school_id?: string;
  exam_id?: string;
  submission_id?: string;
  owner_type: string;
  owner_id?: string;
  original_name: string;
  content_type: string;
  size_bytes: number;
  hash_sha256: string;
  visibility: string;
  uploaded_by: string;
  created_at: string;
}

export interface FileUploadMetadata {
  owner_type: string;
  owner_id?: string;
  school_id?: string;
  exam_id?: string;
  submission_id?: string;
}

export type FileDownload = ApiBlobResponse;

function fileForm(file: File, metadata: FileUploadMetadata) {
  const body = new FormData();
  body.set("file", file);
  body.set("owner_type", metadata.owner_type);
  if (metadata.owner_id) {
    body.set("owner_id", metadata.owner_id);
  }
  if (metadata.school_id) {
    body.set("school_id", metadata.school_id);
  }
  if (metadata.exam_id) {
    body.set("exam_id", metadata.exam_id);
  }
  if (metadata.submission_id) {
    body.set("submission_id", metadata.submission_id);
  }
  return body;
}

export async function uploadFile(file: File, metadata: FileUploadMetadata) {
  return apiClient.request<{ file: FileAsset }>("/api/v1/files", {
    method: "POST",
    body: fileForm(file, metadata)
  });
}

export function uploadFileWithProgress(file: File, metadata: FileUploadMetadata, onProgress: (percent: number) => void) {
  return apiClient.upload<{ file: FileAsset }>("/api/v1/files", fileForm(file, metadata), onProgress);
}

export async function downloadFileBlob(fileId: string): Promise<FileDownload> {
  return apiClient.requestBlob(`/api/v1/files/${encodeURIComponent(fileId)}/download`);
}
