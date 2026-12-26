import { Type } from "@earendil-works/pi-ai";
import { defineTool, type ToolRegistration } from "@earendil-works/pi-durable";

// The model names workspace files to hand back to the user. Go validates the
// path again against the Agent's workspace, stores the artifact and delivers it
// to Web and (when the channel supports it) to the chat platform.

export type ArtifactFile = { path: string; name?: string };
type Request = (
  files: ArtifactFile[],
  signal?: AbortSignal,
) => Promise<unknown>;

export function artifactTools(request: Request): ToolRegistration[] {
  return [
    defineTool({
      name: "deliver_file",
      description:
        "Deliver files from the current Agent workspace to the user as downloadable artifacts. Use this when the user asked for a generated file or a file you created should be handed back. Paths must be relative to the workspace and stay inside it. Supported: ordinary files up to the platform limit; the user can download them in the web console and supported chat channels receive them as file messages. Do not call this for files the user only asked you to read.",
      parameters: Type.Object({
        files: Type.Array(
          Type.Object({
            path: Type.String({ minLength: 1, maxLength: 1024 }),
            name: Type.Optional(Type.String({ maxLength: 200 })),
          }),
          { minItems: 1, maxItems: 8 },
        ),
      }),
      replay: "safe",
      executionMode: "sequential",
      outputLimits: { maxBytes: 20000, maxLines: 500 },
      execute: async ({ files }, _api, context) => ({
        output: [
          {
            type: "text" as const,
            text: JSON.stringify(await request(files, context.abortSignal)),
          },
        ],
      }),
    }),
  ];
}
