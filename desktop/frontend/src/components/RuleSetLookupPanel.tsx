import { Button, Disclosure, Label, SearchField, Spinner } from "@heroui/react";
import { Search } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { appServices, type RuleSetLookup, type RuleSetSnapshot } from "../platform/services";
import { useI18n } from "../i18n/i18n";
import { Notice } from "./ui/Notice";
import { NoticeTransition } from "./ui/NoticeTransition";

type Props = {
  snapshot: RuleSetSnapshot | null;
  outboundLabel: (id: string) => string;
  disabled: boolean;
};

export function RuleSetLookupPanel({ snapshot, outboundLabel, disabled }: Props) {
  const { locale } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const [input, setInput] = useState("");
  const [result, setResult] = useState<RuleSetLookup | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const generation = useRef(0);
  useEffect(() => {
    generation.current++;
    setResult(null);
    setBusy(false);
    setError("");
    return () => { generation.current++; };
  }, [snapshot, disabled]);

  const run = async () => {
    if (!snapshot || disabled || busy || !input.trim()) return;
    const request = ++generation.current;
    setBusy(true);
    setResult(null);
    setError("");
    try {
      const next = await appServices.ruleSets.lookup(input.trim(), snapshot.revision);
      if (request === generation.current) setResult(next);
    } catch (e) {
      if (request === generation.current) setError(String(e));
    } finally {
      if (request === generation.current) setBusy(false);
    }
  };

  return (
    <Disclosure className="ruleset-lookup" isDisabled={!snapshot}>
      <Disclosure.Heading level={3}><Disclosure.Trigger>
        <Search size={16} />{text("查询规则命中", "Check a destination")}<Disclosure.Indicator />
      </Disclosure.Trigger></Disclosure.Heading>
      <Disclosure.Content><Disclosure.Body>
        <p className="routing-rulesets-note">{text("按已保存的域名或 IP 规则预览。实际出口还受进程、DNS 和当前 TUN 配置影响。", "Preview saved rules only. Processes, DNS and the active TUN configuration can affect live traffic.")}</p>
        <div className="ruleset-lookup-form">
          <SearchField value={input} onSubmit={() => void run()}
            onChange={value => { generation.current++; setBusy(false); setInput(value); setResult(null); setError(""); }}>
            <Label>{text("域名或 IP", "Domain or IP")}</Label>
            <SearchField.Group>
              <SearchField.Input placeholder="example.com" maxLength={253} />
              <SearchField.ClearButton />
            </SearchField.Group>
          </SearchField>
          <Button size="sm" onPress={() => void run()} isDisabled={disabled || busy || !input.trim()}>
            {busy && <Spinner aria-hidden="true" size="sm" />}{text("查询", "Check")}
          </Button>
        </div>
        <Notice visible={!!error} intent="error">{error}</Notice>
        <NoticeTransition>
          {result && <div role="status" className="ruleset-lookup-result">
            <strong>{result.target} → {outboundLabel(result.outbound)}</strong>
            <span>{result.winner
              ? text("采用订阅 ", "Selected subscription · ") + result.matches.find(row => row.id === result.winner)?.name
              : result.manual ? text("采用手动规则 ", "Manual rule · ") + result.manual
              : text("没有匹配的规则，使用默认出口。", "No matches. Using the default outbound.")}</span>
            {result.manual && result.winner && <span>{text("被覆盖的手动规则 ", "Overridden manual rule · ")}{result.manual}</span>}
            {result.matches.map(hit => <span key={hit.id}>{hit.name} · {hit.kind} · <code>{hit.value}</code> · {text("优先级 ", "Priority ")}{hit.priority} → {outboundLabel(hit.outbound)}</span>)}
          </div>}
        </NoticeTransition>
      </Disclosure.Body></Disclosure.Content>
    </Disclosure>
  );
}
