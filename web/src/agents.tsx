import {
  AgentPolicySettings,
  defaultAgentPolicy,
  type AgentPolicy,
} from "./agent-policy";
import { Icon } from "./icons";
import { CapabilitySettings } from "./capabilities";
import { KnowledgeBindings } from "./knowledge-bindings";
import { KnowledgeDialog as SettingsDialog } from "./knowledge-dialog";
import { isAllSpace } from "./catalog-scope";
import { MessageMarkdown } from "./message-markdown";
import { FormEvent, useEffect, useState } from "react";
export type ModelOptions = {
  display_name: string;
  api: "openai-completions" | "openai-responses" | "anthropic-messages";
  context_window: number;
  max_tokens: number;
  reasoning: boolean;
  thinking_level: "off" | "minimal" | "low" | "medium" | "high";
  temperature: number | null;
  top_p: number | null;
  max_tokens_field: "" | "max_tokens" | "max_completion_tokens";
  input: string[];
};
export type Model = {
  options: ModelOptions;
  provider: string;
  id: number;
  base_url: string;
  name: string;
  has_key: boolean;
  version: number;
  archived: boolean;
};
export type Agent = {
  policy: AgentPolicy;
  advanced_tools_available?: boolean;
  id: string;
  name: string;
  instructions: string;
  enabled: boolean;
  fallback_model_ids: number[];
  model_id: number;
  archived: boolean;
  /** Names only; values stay encrypted on the server. */
  env_keys?: string[];
};
type Api = <T>(path: string, method?: string, body?: unknown) => Promise<T>;
// Model rows can share a model name and base URL while using different keys, so
// the operator's connection name leads and the technical fields follow as
// disambiguation rather than as the primary label.
export function modelLabel(model: Model) {
  const label = model.options.display_name?.trim();
  const technical = `${model.name} · ${model.base_url}`;
  const base = label ? `${label}（${technical}）` : technical;
  return model.archived ? `${base} · 已归档` : base;
}

// Lists are narrow, so they show the operator's connection name and fall back to
// the technical model name; the full label belongs in a select.
export function modelShortName(model?: Model) {
  if (!model) return "";
  return model.options.display_name?.trim() || model.name;
}

const errorText = (error: unknown) =>
  error instanceof Error ? error.message : "操作未完成，请稍后重试。";
export function AgentWorkspace({
  request,
  agents,
  models,
  space,
  onSpaceAgent,
  onSwitchSpace,
  onSaved,
  onSelect,
}: {
  request: Api;
  agents: Agent[];
  models: Model[];
  space: string;
  onSpaceAgent: (id: string) => void;
  onSwitchSpace: (id: string) => void;
  onSaved: () => Promise<void>;
  onSelect: (id: string) => void;
}) {
  const blank = {
    policy: defaultAgentPolicy,
    id: "",
    name: "",
    instructions: "你是一位简洁、可靠的助手。请使用用户的语言回答。",
    enabled: true,
    model_id: models.find((model) => !model.archived)?.id ?? 1,
    fallback_model_ids: [],
    archived: false,
  };
  const [editor, setEditor] = useState<Agent>(agents[0] ?? blank);
  // "All" is an overview: you can see and switch Agents, but editing happens in
  // one space, because every field below belongs to a single Agent.
  const all = isAllSpace(space);
  useEffect(() => {
    if (all || !space) return;
    const target = agents.find((agent) => agent.id === space);
    if (target && target.id !== editor.id) chooseAgent(target);
  }, [space, all]);
  const [tab, setTab] = useState<
    "basic" | "session" | "context" | "output" | "knowledge" | "tools"
  >("basic");
  const [error, setError] = useState("");
  const [feedback, setFeedback] = useState("");
  const [pending, setPending] = useState(false);
  const [advancedConfirmed, setAdvancedConfirmed] = useState(false);
  const [fallbackPick, setFallbackPick] = useState("");
  const [envDraft, setEnvDraft] = useState<{ key: string; value: string }[]>([]);
  const [envRemove, setEnvRemove] = useState<string[]>([]);
  const [envNew, setEnvNew] = useState({ key: "", value: "" });
  const [envRevealed, setEnvRevealed] = useState<Record<string, string>>({});
  const [envRevealUntil, setEnvRevealUntil] = useState(0);
  const [envPassword, setEnvPassword] = useState("");
  const [envRevealPending, setEnvRevealPending] = useState(false);
  const [envRevealOpen, setEnvRevealOpen] = useState(false);
  const [instructionsPreview, setInstructionsPreview] = useState(false);
  const [archiveOpen, setArchiveOpen] = useState(false);
  const [archiveError, setArchiveError] = useState("");
  const [purgeOpen, setPurgeOpen] = useState(false);
  const [purgeConfirm, setPurgeConfirm] = useState("");
  const [purgeError, setPurgeError] = useState("");
  const savedAgent = agents.find((agent) => agent.id === editor.id);
  const advancedNeedsConfirm =
    editor.policy.advanced_tools &&
    !savedAgent?.policy.advanced_tools &&
    !advancedConfirmed;
  function selectTab(next: typeof tab) {
    setTab(next);
    setFeedback("");
    setError("");
  }
  function chooseAgent(agent: Agent) {
    setEditor(agent);
    setEnvDraft([]);
    setEnvRemove([]);
    setEnvRevealed({});
    setEnvRevealUntil(0);
    setEnvRevealOpen(false);
    setEnvPassword("");
    setTab("basic");
    setError("");
    setFeedback("");
  }
  // Reading stored values needs a fresh password confirmation; the server owns
  // the expiry so a stale page cannot keep secrets readable.
  async function revealEnvironment() {
    setEnvRevealPending(true);
    setError("");
    try {
      await request("/auth/confirm", "POST", { password: envPassword });
      const revealed = await request<{
        env: Record<string, string>;
        reveal_until: number;
      }>(`/agents/${editor.id}/environment`);
      setEnvRevealed(revealed.env ?? {});
      setEnvRevealUntil(revealed.reveal_until ?? 0);
      setEnvPassword("");
      setEnvRevealOpen(false);
    } catch (failure) {
      setError(errorText(failure));
    } finally {
      setEnvRevealPending(false);
    }
  }
  async function action(work: () => Promise<void>) {
    setPending(true);
    setError("");
    setFeedback("");
    try {
      await work();
      await onSaved();
    } catch (error) {
      setError(errorText(error));
    } finally {
      setPending(false);
    }
  }
  async function copyAgent() {
    if (!editor.id) return;
    await action(async () => {
      const copied = await request<Agent>(
        `/agents/${editor.id}/copy`,
        "POST",
      );
      chooseAgent(copied);
      setFeedback(
        `已复制为“${copied.name}”，新助手默认停用；核对配置后再启用。`,
      );
    });
  }
  async function saveAgent(event: FormEvent) {
    event.preventDefault();
    if (advancedNeedsConfirm) {
      setError(
        "开启本地工作区工具前，请勾选“我了解风险，仅对可信 Agent 开启”。",
      );
      return;
    }
    await action(async () => {
      const agent = await request<Agent>(
        editor.id ? `/agents/${editor.id}` : "/agents",
        editor.id ? "PUT" : "POST",
        {
          policy: editor.policy,
          name: editor.name,
          instructions: editor.instructions,
          enabled: editor.enabled,
          model_id: editor.model_id,
          fallback_model_ids: editor.fallback_model_ids,
          env: Object.fromEntries(
            envDraft
              .map((item) => [item.key.trim(), item.value] as const)
              .filter(([key, value]) => key && value),
          ),
          env_remove: envRemove,
        },
      );
      setEditor(agent);
      setEnvDraft([]);
      setEnvRemove([]);
      setFeedback("助手已保存，新任务使用新配置；已有任务保持提交时的配置。");
    });
  }
  return (
    <div className="agents-workspace">
      <section className="agents-list">
        <div className="knowledge-section-head pane-heading">
          <h2>Agent 列表</h2>
          <button
            disabled={pending}
            onClick={() => {
              chooseAgent(blank);
            }}
          >
            新建助手
          </button>
        </div>
        {agents.map((agent) => (
          <div
            className={`agent-card ${editor.id === agent.id ? "selected" : ""} ${
              agent.archived ? "is-archived" : ""
            }`}
            key={agent.id}
          >
            <button
              className="agent-card-select"
              disabled={pending}
              onClick={() => {
                chooseAgent(agent);
              }}
            >
              <strong title={agent.name}>{agent.name}</strong>
              <small
                title={
                  (agent.archived
                    ? "已归档"
                    : agent.enabled
                      ? "接收新任务"
                      : "已停用") +
                  " · " +
                  (modelShortName(
                    models.find((model) => model.id === agent.model_id),
                  ) ?? "模型不可用")
                }
              >
                {agent.archived
                  ? "已归档"
                  : agent.enabled
                    ? "接收新任务"
                    : "已停用"}{" "}
                ·{" "}
                {modelShortName(
                  models.find((model) => model.id === agent.model_id),
                ) ?? "模型不可用"}
              </small>
            </button>
            <button
              className="agent-card-action"
              disabled={pending}
              onClick={() => onSelect(agent.id)}
            >
              <Icon name={agent.archived ? "history" : "chat"} size={14} />
              {agent.archived ? "查看历史" : "进入对话"}
            </button>
          </div>
        ))}
        <p className="muted">
          每个 Agent 独立选择模型、Skills、MCP
          工具和知识库。默认助手保留，可以停用。
        </p>
      </section>
      {all ? (
        <section className="agent-editor agent-overview">
          <div className="agent-editor-heading">
            <h2>全部 Agent</h2>
          </div>
          <p className="muted">
            共 {agents.length} 个 Agent（{agents.filter((a) => !a.archived).length}{" "}
            个未归档）。选择一个进入它的空间后再编辑；这里的字段都属于单个
            Agent，不能批量修改。
          </p>
          <ul className="agent-overview-list">
            {agents.map((agent) => (
              <li key={agent.id}>
                <button
                  type="button"
                  className="agent-overview-row"
                  onClick={() => onSwitchSpace(agent.id)}
                >
                  <strong title={agent.name}>{agent.name}</strong>
                  <small>
                    {agent.archived
                      ? "已归档"
                      : agent.enabled
                        ? "接收新任务"
                        : "已停用"}
                    {" · "}
                    {modelShortName(
                      models.find((model) => model.id === agent.model_id),
                    ) ?? "模型不可用"}
                  </small>
                  <Icon name="arrow-right" size={14} />
                </button>
              </li>
            ))}
          </ul>
        </section>
      ) : (
      <section className="agent-editor">
        <div className="agent-editor-heading">
          <h2 title={editor.id ? editor.name : undefined}>
            {editor.id ? editor.name : "新建助手"}
          </h2>
          {editor.id && (
            <button
              type="button"
              disabled={pending}
              onClick={() => void copyAgent()}
            >
              <Icon name="copy" size={14} /> 复制助手
            </button>
          )}
        </div>
        <nav className="editor-tabs" aria-label="Agent 配置">
          <button
            aria-pressed={tab === "basic"}
            onClick={() => selectTab("basic")}
          >
            基本信息
          </button>
          {(
            [
              ["session", "会话限制"],
              ["context", "上下文"],
              ["output", "回复输出"],
            ] as const
          ).map(([key, label]) => (
            <button
              key={key}
              aria-pressed={tab === key}
              onClick={() => selectTab(key)}
            >
              {label}
            </button>
          ))}
          <button
            disabled={!editor.id}
            aria-pressed={tab === "knowledge"}
            onClick={() => selectTab("knowledge")}
          >
            知识库关联
          </button>
          <button
            disabled={!editor.id}
            aria-pressed={tab === "tools"}
            onClick={() => selectTab("tools")}
          >
            工具授权
          </button>
        </nav>
        {tab === "knowledge" ? (
          <KnowledgeBindings
            key={editor.id}
            request={request}
            agentID={editor.id}
            agentName={editor.name}
            readOnly={editor.archived}
          />
        ) : tab === "tools" ? (
          <CapabilitySettings
            key={editor.id}
            request={request}
            agentID={editor.id}
            agentName={editor.name}
            readOnly={editor.archived}
          />
        ) : (
          <>
            <form onSubmit={saveAgent}>
              <fieldset disabled={pending || editor.archived}>
                {tab === "basic" ? (
                  <>
                    <label>
                      助手名称
                      <input
                        required
                        maxLength={100}
                        value={editor.name}
                        onChange={(event) =>
                          setEditor({ ...editor, name: event.target.value })
                        }
                      />
                    </label>
                    <label>
                      使用模型
                      <select
                        required
                        aria-label="使用模型"
                        value={editor.model_id}
                        onChange={(event) =>
                          setEditor({
                            ...editor,
                            model_id: Number(event.target.value),
                            fallback_model_ids: editor.fallback_model_ids.filter(
                              (id) => id !== Number(event.target.value),
                            ),
                          })
                        }
                      >
                        {models
                          .filter(
                            (model) =>
                              !model.archived || model.id === editor.model_id,
                          )
                          .map((model) => (
                            <option key={model.id} value={model.id}>
                              {/* The connection name is the operator's own label and is
                                  what distinguishes two entries that point at the same
                                  model with different keys. */}
                              {modelLabel(model)}
                            </option>
                          ))}
                      </select>
                    </label>
                    <div className="agent-fallback">
                      <span className="agent-fallback-label">兜底模型</span>
                      <p className="muted">
                        主模型在产生回答或调用工具前失败时，按顺序尝试。
                      </p>
                      <div className="agent-fallback-list">
                        {(editor.fallback_model_ids ?? []).map((id, index) => {
                          const item = models.find((model) => model.id === id);
                          return (
                            <div className="agent-fallback-item" key={id}>
                              <span>{index + 1}. {item?.name ?? `#${id}`}</span>
                              <button
                                type="button"
                                disabled={index === 0}
                                aria-label={`上移 ${item?.name ?? id}`}
                                onClick={() => {
                                  const next = [...editor.fallback_model_ids];
                                  [next[index - 1], next[index]] = [next[index], next[index - 1]];
                                  setEditor({ ...editor, fallback_model_ids: next });
                                }}
                              >
                                上移
                              </button>
                              <button
                                type="button"
                                disabled={index === editor.fallback_model_ids.length - 1}
                                aria-label={`下移 ${item?.name ?? id}`}
                                onClick={() => {
                                  const next = [...editor.fallback_model_ids];
                                  [next[index + 1], next[index]] = [next[index], next[index + 1]];
                                  setEditor({ ...editor, fallback_model_ids: next });
                                }}
                              >
                                下移
                              </button>
                              <button
                                type="button"
                                aria-label={`移除 ${item?.name ?? id}`}
                                onClick={() =>
                                  setEditor({
                                    ...editor,
                                    fallback_model_ids: editor.fallback_model_ids.filter(
                                      (value) => value !== id,
                                    ),
                                  })
                                }
                              >
                                移除
                              </button>
                            </div>
                          );
                        })}
                        {!(editor.fallback_model_ids ?? []).length && (
                          <p className="muted">尚未配置兜底模型。</p>
                        )}
                      </div>
                      <div className="agent-fallback-add">
                        <select
                          aria-label="添加兜底模型"
                          value={fallbackPick}
                          onChange={(event) => setFallbackPick(event.target.value)}
                        >
                          <option value="">选择模型</option>
                          {models
                            .filter(
                              (model) =>
                                !model.archived &&
                                model.id !== editor.model_id &&
                                !editor.fallback_model_ids.includes(model.id),
                            )
                            .map((model) => (
                              <option key={model.id} value={model.id}>
                                {modelLabel(model)}
                              </option>
                            ))}
                        </select>
                        <button
                          type="button"
                          disabled={!fallbackPick || (editor.fallback_model_ids ?? []).length >= 5}
                          onClick={() => {
                            if (!fallbackPick) return;
                            setEditor({
                              ...editor,
                              fallback_model_ids: [
                                ...editor.fallback_model_ids,
                                Number(fallbackPick),
                              ],
                            });
                            setFallbackPick("");
                          }}
                        >
                          添加
                        </button>
                      </div>
                    </div>
                    <div className="markdown-field">
                      <div className="markdown-field-head">
                        <label htmlFor="agent-role">角色指令</label>
                        <div className="markdown-field-tabs" role="group" aria-label="角色指令编辑模式">
                          <button
                            type="button"
                            aria-pressed={!instructionsPreview}
                            onClick={() => setInstructionsPreview(false)}
                          >
                            编辑
                          </button>
                          <button
                            type="button"
                            aria-pressed={instructionsPreview}
                            onClick={() => setInstructionsPreview(true)}
                          >
                            预览
                          </button>
                        </div>
                      </div>
                      {instructionsPreview ? (
                        <div className="markdown-preview agent-instructions-preview">
                          <MessageMarkdown
                            content={
                              editor.instructions || "尚未填写角色指令。"
                            }
                          />
                        </div>
                      ) : (
                        <textarea
                          id="agent-role"
                          rows={8}
                          maxLength={20000}
                          value={editor.instructions}
                          onChange={(event) =>
                            setEditor({
                              ...editor,
                              instructions: event.target.value,
                            })
                          }
                        />
                      )}
                    </div>
                    <label>
                      时区
                      <input
                        required
                        list="agent-timezones"
                        maxLength={128}
                        value={editor.policy.timezone}
                        onChange={(event) =>
                          setEditor({ ...editor, policy: { ...editor.policy, timezone: event.target.value } })
                        }
                        placeholder="Asia/Shanghai"
                      />
                    </label>
                    <datalist id="agent-timezones">
                      <option value="Asia/Shanghai">北京时间</option>
                      <option value="Asia/Hong_Kong">香港时间</option>
                      <option value="Asia/Tokyo">东京时间</option>
                      <option value="America/New_York">纽约时间</option>
                      <option value="Europe/London">伦敦时间</option>
                      <option value="UTC">协调世界时</option>
                    </datalist>
                    <p className="muted">
                      自动向助手提供每轮消息的接收时间，用于理解“今天”“明天”等相对日期。
                    </p>
                    <div className="agent-env">
                      <span className="agent-fallback-label">系统环境变量</span>
                      <p className="muted">
                        供 Skills 和本地工作区命令读取的常量或密钥。值加密保存、永不回显；此处留空表示保留原值。
                      </p>
                      {!!(editor.env_keys ?? []).filter(
                        (key) => !envRemove.includes(key),
                      ).length && (
                        <div className="agent-env-reveal">
                          {envRevealOpen ? (
                            // Not a <form>: the editor is already a form, and
                            // browsers drop a nested one, which would submit the
                            // Agent instead of confirming the password.
                            <div className="agent-env-confirm">
                              <input
                                type="password"
                                autoComplete="current-password"
                                aria-label="管理员密码"
                                placeholder="输入管理员密码"
                                value={envPassword}
                                onChange={(event) =>
                                  setEnvPassword(event.target.value)
                                }
                              />
                              <button
                                type="button"
                                disabled={envRevealPending || !envPassword}
                                onClick={() => void revealEnvironment()}
                              >
                                {envRevealPending ? "正在验证…" : "验证并查看"}
                              </button>
                              <button
                                type="button"
                                onClick={() => {
                                  setEnvRevealOpen(false);
                                  setEnvPassword("");
                                }}
                              >
                                取消
                              </button>
                            </div>
                          ) : (
                            <>
                              <button
                                type="button"
                                onClick={() => {
                                  setEnvRevealOpen(true);
                                  setError("");
                                }}
                              >
                                验证后查看已保存的值
                              </button>
                              {!!envRevealUntil && (
                                <small className="muted">
                                  已临时解锁，{Math.max(
                                    0,
                                    Math.ceil(
                                      (envRevealUntil * 1000 - Date.now()) / 1000,
                                    ),
                                  )}{" "}
                                  秒内可查看；再次修改以输入框内容为准。
                                </small>
                              )}
                            </>
                          )}
                        </div>
                      )}
                      <div className="agent-env-list">
                        {(editor.env_keys ?? [])
                          .filter((key) => !envRemove.includes(key))
                          .map((key) => {
                            const draft = envDraft.find(
                              (item) => item.key === key,
                            );
                            return (
                              <div className="agent-env-item" key={key}>
                                <code>{key}</code>
                                <input
                                  type={
                                    envRevealed[key] === undefined
                                      ? "password"
                                      : "text"
                                  }
                                  autoComplete="new-password"
                                  aria-label={`${key} 的值`}
                                  placeholder="留空保留原值"
                                  value={
                                    envRevealed[key] !== undefined
                                      ? envRevealed[key]
                                      : (draft?.value ?? "")
                                  }
                                  onChange={(event) => {
                                    const value = event.target.value;
                                    setEnvDraft((items) =>
                                      items.some((item) => item.key === key)
                                        ? items.map((item) =>
                                            item.key === key
                                              ? { key, value }
                                              : item,
                                          )
                                        : [...items, { key, value }],
                                    );
                                  }}
                                />
                                <button
                                  type="button"
                                  aria-label={`删除环境变量 ${key}`}
                                  onClick={() =>
                                    setEnvRemove([...envRemove, key])
                                  }
                                >
                                  删除
                                </button>
                              </div>
                            );
                          })}
                        {!(editor.env_keys ?? []).length && (
                          <p className="muted">尚未配置系统环境变量。</p>
                        )}
                      </div>
                      <div className="agent-env-add">
                        <input
                          aria-label="新环境变量名"
                          placeholder="变量名，例如 API_TOKEN"
                          value={envNew.key}
                          onChange={(event) =>
                            setEnvNew({ ...envNew, key: event.target.value })
                          }
                        />
                        <input
                          type="password"
                          autoComplete="new-password"
                          aria-label="新环境变量值"
                          placeholder="变量值"
                          value={envNew.value}
                          onChange={(event) =>
                            setEnvNew({ ...envNew, value: event.target.value })
                          }
                        />
                        <button
                          type="button"
                          disabled={!envNew.key.trim() || !envNew.value}
                          onClick={() => {
                            const key = envNew.key.trim();
                            setEnvRemove(envRemove.filter((item) => item !== key));
                            setEnvDraft((items) => [
                              ...items.filter((item) => item.key !== key),
                              { key, value: envNew.value },
                            ]);
                            setEnvNew({ key: "", value: "" });
                          }}
                        >
                          添加
                        </button>
                      </div>
                      {envDraft.some(
                        (item) =>
                          !(editor.env_keys ?? []).includes(item.key) &&
                          item.value,
                      ) && (
                        <div className="agent-env-pending">
                          {envDraft
                            .filter(
                              (item) =>
                                !(editor.env_keys ?? []).includes(item.key) &&
                                item.value,
                            )
                            .map((item) => (
                              <div className="agent-env-item" key={item.key}>
                                <code>{item.key}</code>
                                <span className="muted">保存后生效</span>
                                <button
                                  type="button"
                                  aria-label={`移除待保存的环境变量 ${item.key}`}
                                  onClick={() =>
                                    setEnvDraft((items) =>
                                      items.filter(
                                        (entry) => entry.key !== item.key,
                                      ),
                                    )
                                  }
                                >
                                  移除
                                </button>
                              </div>
                            ))}
                        </div>
                      )}
                    </div>
                    <p className="muted">
                      环境变量只注入该助手的工作区命令，不会进入平台进程、MCP 或其他助手；输出中的同名值会被脱敏。
                    </p>
                    <label className="checkbox-label">
                      <input
                        type="checkbox"
                        checked={editor.enabled}
                        onChange={(event) =>
                          setEditor({
                            ...editor,
                            enabled: event.target.checked,
                          })
                        }
                      />
                      允许接收新任务
                    </label>
                    <p className="muted">
                      停用后拒绝新消息，已有任务继续执行；可在对应会话单独取消。
                    </p>
                    {editor.advanced_tools_available === false ? (
                      <p className="permission-notice">
                        当前部署已通过 SIAGENT_DISABLE_ADVANCED_TOOLS 禁用高级工具，无法为任何助手开启。
                      </p>
                    ) : (
                      <>
                        <label className="checkbox-label">
                          <input
                            type="checkbox"
                            checked={editor.policy.advanced_tools}
                            onChange={(event) => {
                              setAdvancedConfirmed(false);
                              setEditor({
                                ...editor,
                                policy: {
                                  ...editor.policy,
                                  advanced_tools: event.target.checked,
                                },
                              });
                            }}
                          />
                          允许此 Agent 使用本地工作区工具（read / write / edit /
                          bash / deliver_file）
                        </label>
                        {editor.policy.advanced_tools && (
                          <>
                            <p className="permission-notice">
                              这些工具可以读写服务器文件并执行命令，并可通过 deliver_file 把工作区文件作为产物发送给用户（Web 可直接下载，支持出站文件的渠道会收到文件消息）。工作目录约定不是操作系统沙箱；对外客服、纯知识库问答建议保持关闭。开启与关闭都会写入审计记录。
                            </p>
                            <label className="checkbox-label">
                              <input
                                type="checkbox"
                                required
                                checked={advancedConfirmed}
                                onChange={(event) =>
                                  setAdvancedConfirmed(event.target.checked)
                                }
                              />
                              我了解风险，仅对可信 Agent 开启
                            </label>
                          </>
                        )}
                      </>
                    )}
                  </>
                ) : (
                  <AgentPolicySettings
                    section={tab}
                    value={editor.policy}
                    onChange={(policy) => setEditor({ ...editor, policy })}
                  />
                )}
                {!models.some((model) => !model.archived) && (
                  <p className="permission-notice">
                    请先在 <a href="#/settings/models">模型连接</a>
                    中保存一个可用连接，再创建 Agent。
                  </p>
                )}
                <button
                  className="primary"
                  disabled={
                    !models.some((model) => !model.archived) ||
                    advancedNeedsConfirm
                  }
                >
                  {editor.id ? "保存助手" : "创建助手"}
                </button>
              </fieldset>
            </form>
            {editor.archived ? (
              <section className="agent-archive" aria-label="彻底删除助手">
                <div className="agent-archive-head">
                  <div>
                    <h3>已归档</h3>
                    <p>
                      只能查看历史，不能继续提交消息。若确定不再需要，可以彻底删除。
                    </p>
                  </div>
                  <button
                    type="button"
                    className="danger-ghost"
                    disabled={pending}
                    onClick={() => {
                      setPurgeOpen(true);
                      setPurgeConfirm("");
                      setPurgeError("");
                    }}
                  >
                    彻底删除
                  </button>
                </div>
                <p className="agent-archive-hint">
                  彻底删除会移除该助手的全部会话、任务、工具记录与工作区，且无法恢复。
                </p>
              </section>
            ) : (
              editor.id && (
                <section className="agent-archive" aria-label="归档助手">
                  <div className="agent-archive-head">
                    <div>
                      <h3>归档助手</h3>
                      <p>
                        归档后保留会话和任务历史，但无法恢复，也不再接收新消息。
                      </p>
                    </div>
                    <button
                      type="button"
                      className="danger-ghost"
                      disabled={pending}
                      onClick={() => {
                        setArchiveOpen(true);
                        setArchiveError("");
                      }}
                    >
                      归档助手
                    </button>
                  </div>
                  {/* The server enforces both preconditions. Stating them here
                      turns a rejected request into an instruction; without this
                      the control read as missing rather than as blocked. */}
                  <p className="agent-archive-hint">
                    {editor.enabled
                      ? "归档前须先在“基本信息”停用此助手并保存。"
                      : "若仍提示失败，请到渠道接入解除此助手的绑定。"}
                  </p>
                </section>
              )
            )}
          </>
        )}
      </section>
      )}
      {purgeOpen && editor.id && (
        <SettingsDialog
          title={`彻底删除助手“${editor.name}”？`}
          pending={pending}
          onClose={() => setPurgeOpen(false)}
        >
          <p>
            这会永久删除该助手的全部会话、消息、任务、工具记录、用量记录和工作区文件。此操作无法撤销。
          </p>
          <p className="muted">
            如需确认，请输入助手名称“{editor.name}”。
          </p>
          <label>
            助手名称
            <input
              value={purgeConfirm}
              onChange={(event) => setPurgeConfirm(event.target.value)}
              autoComplete="off"
              spellCheck={false}
            />
          </label>
          {purgeError && (
            <p role="alert" className="error">
              {purgeError}
            </p>
          )}
          <footer>
            <button
              data-dialog-cancel
              disabled={pending}
              onClick={() => setPurgeOpen(false)}
            >
              取消
            </button>
            <button
              className="danger-button"
              disabled={pending || purgeConfirm !== editor.name}
              onClick={async () => {
                setPending(true);
                setPurgeError("");
                try {
                  await request(`/agents/${editor.id}/purge`, "DELETE", {
                    confirm: purgeConfirm,
                  });
                  setPurgeOpen(false);
                  await onSaved();
                  setEditor(blank);
                  setFeedback("助手已彻底删除。");
                } catch (failure) {
                  setPurgeError(errorText(failure));
                } finally {
                  setPending(false);
                }
              }}
            >
              {pending ? "正在删除…" : "彻底删除"}
            </button>
          </footer>
        </SettingsDialog>
      )}
      {archiveOpen && editor.id && (
        <SettingsDialog
          title={`归档助手“${editor.name}”？`}
          pending={pending}
          onClose={() => setArchiveOpen(false)}
        >
          <p>
            归档是永久操作：此助手不再接收新消息，也不能恢复配置。已有会话和任务历史保留，可继续查看。
          </p>
          <p className="muted">
            {editor.enabled
              ? "此助手仍在接收任务。请先在“基本信息”中关闭接收并保存，再归档。"
              : "归档前须解除所有渠道绑定；若下方提示失败，请到渠道接入解除。"}
          </p>
          {archiveError && (
            <p role="alert" className="error">
              {archiveError}
            </p>
          )}
          <footer>
            <button
              data-dialog-cancel
              disabled={pending}
              onClick={() => setArchiveOpen(false)}
            >
              取消
            </button>
            <button
              className="danger-button"
              disabled={pending}
              onClick={async () => {
                setPending(true);
                setArchiveError("");
                try {
                  await request(`/agents/${editor.id}`, "DELETE");
                  setEditor({ ...editor, archived: true, enabled: false });
                  setArchiveOpen(false);
                  // Refresh so the list shows the archived state instead of
                  // keeping a stale "enter chat" action.
                  await onSaved();
                  setFeedback("助手已归档，历史仍可查看。");
                } catch (failure) {
                  setArchiveError(errorText(failure));
                } finally {
                  setPending(false);
                }
              }}
            >
              {pending ? "正在归档…" : "确认归档"}
            </button>
          </footer>
        </SettingsDialog>
      )}
      {error && (
        <p className="error agents-feedback" role="alert">
          {error}
        </p>
      )}
      {feedback && (
        <p className="success agents-feedback" role="status">
          {feedback}
        </p>
      )}
    </div>
  );
}
