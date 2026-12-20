import { skipToken, useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { listStudents } from "../../api/org";
import { getQuestionAppealAnswerImage, getQuestionAppealContext, type PublishedQuestionAppeal } from "../../api/questionAppeals";

// 教师核对的材料只随选择或显式刷新更新，切回窗口、网络恢复都不能替换提交依据。
const reads = {
  staleTime: 0, gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false,
  networkMode: "always"
} as const;

export function useQuestionAppealIdentities(authorization: string, appeals: PublishedQuestionAppeal[], refresh: number, canRead: boolean) {
  // 仅管理视角有权按队列里的学生批量补读姓名和学号。个人视角连查询键也不带学生标识。
  const ids = canRead ? [...new Set(appeals.flatMap(appeal => appeal.student_id ? [appeal.student_id] : []))] : [];
  return useQuery({
    ...reads, queryKey: ["question-appeal", authorization, "students", ids, refresh],
    queryFn: ids.length ? async ({ signal }) => {
      const batches = Array.from({ length: Math.ceil(ids.length / 200) }, (_, index) => ids.slice(index * 200, (index + 1) * 200));
      const pages = await Promise.all(batches.map(batch => listStudents({ ids: batch, limit: 200 }, signal)));
      return Object.fromEntries(pages.flatMap(page => page.students.map(student => [student.id, `${student.name} · ${student.student_no}`])));
    } : skipToken
  });
}

function useAnswerImageURL(blob?: Blob) {
  const [image, setImage] = useState<{ blob: Blob; url: string }>();
  useEffect(() => {
    if (!blob) { setImage(undefined); return; }
    // 查询只保存文件。URL 由当前视图创建和撤销，迟到且已取消的文件不会分配 URL。
    let url: string;
    try { url = URL.createObjectURL(blob); }
    catch { setImage({ blob, url: "" }); return; }
    setImage({ blob, url });
    return () => URL.revokeObjectURL(url);
  }, [blob]);
  return image && image.blob === blob ? image.url : undefined;
}

export function useQuestionAppealMaterials(authorization: string, selected: PublishedQuestionAppeal | undefined, refresh: number, assignedTo?: string) {
  // 队列修订用于分派；提交意见后队列也会变，不能因此自动重读整份材料。
  const key = ["question-appeal", authorization, selected?.tenant_id, selected?.exam_id, selected?.id, refresh] as const;
  const read = selected ? async ({ signal }: { signal: AbortSignal }) => {
    const { context } = await getQuestionAppealContext(selected.id, signal);
    const { appeal } = context;
    if (appeal.id !== selected.id || appeal.tenant_id !== selected.tenant_id || appeal.exam_id !== selected.exam_id ||
        (assignedTo !== undefined && (!assignedTo || appeal.assigned_to !== assignedTo))) {
      throw new Error("该申请已不在当前复核范围，请刷新队列。");
    }
    return context;
  } : undefined;
  const detail = useQuery({ ...reads, queryKey: [...key, "context"], queryFn: read ?? skipToken });
  const context = selected && detail.isSuccess && !detail.isFetching ? detail.data : null;
  // 摘要复用详情接口，但只留下辨认任务所需的字段，不能覆盖已核对的分值或修订。
  const summary = useQuery({
    ...reads, queryKey: [...key, "summary"], enabled: false,
    queryFn: read ? async ({ signal }) => {
      const { appeal } = await read({ signal });
      return { id: appeal.id, exam_name: appeal.exam_name, exam_subject: appeal.exam_subject };
    } : skipToken
  });
  const source = context?.answer_image_ready ? context.appeal : undefined;
  const image = useQuery({
    ...reads, queryKey: [...key, "answer-image", source?.revision, source?.review_source_release_id || source?.source_release_id],
    queryFn: source ? ({ signal }) => getQuestionAppealAnswerImage(source.id, signal) : skipToken
  });
  const url = useAnswerImageURL(source && image.isSuccess && !image.isFetching ? image.data.blob : undefined);
  return {
    context, detail, summary, answerImageURL: url ?? "",
    retryImage: source && (image.isError || url === "") ? () => { void image.refetch(); } : undefined
  };
}
