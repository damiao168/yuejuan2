import { invoke } from "@tauri-apps/api/core";
import type { NativeCommands, SpoolChunkHeaders } from "./nativeCommands.generated";

type Command = keyof NativeCommands;
export type JsonCommand = { [Name in Command]: NativeCommands[Name]["args"] extends ArrayBuffer ? never : Name }[Command];
export type ScopedCommand = { [Name in JsonCommand]: NativeCommands[Name]["args"] extends Record<string, never> ? never : "sessionId" extends keyof NativeCommands[Name]["args"] ? Name : never }[JsonCommand];
export type NativeResult<Name extends Command> = NativeCommands[Name]["result"];
type Args<Name extends JsonCommand> = NativeCommands[Name]["args"];
export type NativeJsonCallArgs<Name extends JsonCommand> = {} extends Args<Name> ? [args?: Args<Name>] : [args: Args<Name>];
export type ScopedArgs<Name extends ScopedCommand> = Exclude<keyof Args<Name>, "sessionId"> extends never ? Record<string, never> : Omit<Args<Name>, "sessionId">;

export function invokeNative<Name extends JsonCommand>(command: Name, ...[args]: NativeJsonCallArgs<Name>): Promise<NativeResult<Name>> {
  return args === undefined ? invoke(command) : invoke(command, args);
}

// 由会话绑定器组装 sessionId。类型层限制命令及业务参数，原生端再核对真实会话。
export function invokeNativeScoped<Name extends ScopedCommand>(command: Name, args: ScopedArgs<Name>, sessionId: string): Promise<NativeResult<Name>> {
  return invoke(command, { ...args, sessionId });
}

export function invokeRawSpoolChunk(bytes: ArrayBuffer, headers: SpoolChunkHeaders): Promise<NativeResult<"write_spool_local_asset_chunk">> {
  return invoke("write_spool_local_asset_chunk", bytes, { headers: { ...headers } });
}
