import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type MouseEvent } from "react";
import {
  Alert,
  Box,
  Button,
  Chip,
  CircularProgress,
  Container,
  Divider,
  ListItemText,
  MenuItem,
  Paper,
  Popper,
  Stack,
  Tab,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TablePagination,
  TableRow,
  Tabs,
  TextField,
  Tooltip,
  Typography,
} from "@mui/material";

type ExplainPlan = {
  strategy: string;
  access_path: string;
  anchor: string;
  estimated_candidates: number;
  start_estimated_candidates: number;
  end_estimated_candidates?: number;
  node_estimates: Array<{
    alias: string;
    estimated_candidates: number;
  }>;
  filters: string[];
  reason: string;
};

type QueryResult = {
  nodes: Array<Record<string, unknown>>;
  edges: Array<Record<string, unknown>>;
  rows: Array<Record<string, unknown>>;
  plan: string;
};

type DisplayRow = Record<string, unknown>;

type OntologyType = {
  name: string;
  parents?: string[];
  properties?: string[];
};

type EdgeType = {
  name: string;
  properties?: string[];
};

type CompletionSuggestion = {
  value: string;
  detail: string;
  replaceStart: number;
  replaceEnd: number;
};

const initialQuery = "MATCH (n:Person) RETURN n";

async function postQuery<T>(
  cypher: string,
  apiToken: string,
  explain: boolean,
): Promise<T> {
  const response = await fetch("/v1/query", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Authorization: `Bearer ${apiToken}`,
    },
    body: JSON.stringify({ cypher, explain }),
  });
  const body = (await response.json()) as T & { error?: string };
  if (!response.ok) {
    throw new Error(body.error || `Request failed (${response.status})`);
  }
  return body;
}

function displayValue(value: unknown): string {
  if (value === undefined) return "—";
  if (typeof value === "string") return value;
  if (value === null) return "null";
  return JSON.stringify(value);
}

function propertiesForType(
  typeName: string,
  ontologyByName: Map<string, OntologyType>,
  visited = new Set<string>(),
): string[] {
  const ontologyType = ontologyByName.get(typeName);
  if (!ontologyType || visited.has(typeName)) return [];

  const nextVisited = new Set(visited);
  nextVisited.add(typeName);
  const properties = [
    ...(ontologyType.properties ?? []),
    ...(ontologyType.parents ?? []).flatMap((parent) =>
      propertiesForType(parent, ontologyByName, nextVisited),
    ),
  ];
  return Array.from(new Set(properties)).sort();
}

function getCompletionSuggestions(
  query: string,
  cursor: number,
  ontology: OntologyType[],
  edgeTypes: EdgeType[],
  edgeProperties: string[],
): CompletionSuggestion[] {
  const beforeCursor = query.slice(0, cursor);
  const ontologyByName = new Map(ontology.map((type) => [type.name, type]));
  const relationshipTypeContext =
    /-\[\s*(?:[A-Za-z_][A-Za-z0-9_]*\s*)?:\s*([A-Za-z_][A-Za-z0-9_]*)?$/.exec(
      beforeCursor,
    );
  if (relationshipTypeContext) {
    const prefix = relationshipTypeContext[1] ?? "";
    const replaceStart = cursor - prefix.length;
    return edgeTypes
      .map((type) => type.name)
      .filter((name) => name.toLowerCase().startsWith(prefix.toLowerCase()))
      .sort()
      .map((name) => ({
        value: name,
        detail: "Relationship type",
        replaceStart,
        replaceEnd: cursor,
      }));
  }

  const nodeTypeContext = /\(\s*(?:[A-Za-z_][A-Za-z0-9_]*\s*)?:\s*([A-Za-z_][A-Za-z0-9_]*)?$/.exec(
    beforeCursor,
  );
  if (nodeTypeContext) {
    const prefix = nodeTypeContext[1] ?? "";
    const replaceStart = cursor - prefix.length;
    return ontology
      .map((type) => type.name)
      .filter(
        (name) =>
          /^[A-Za-z_][A-Za-z0-9_]*$/.test(name) &&
          name.toLowerCase().startsWith(prefix.toLowerCase()),
      )
      .sort()
      .map((name) => ({
        value: name,
        detail: "Ontology type",
        replaceStart,
        replaceEnd: cursor,
      }));
  }

  const propertyContext = /\b([A-Za-z_][A-Za-z0-9_]*)\.([A-Za-z_][A-Za-z0-9_]*)?$/.exec(
    beforeCursor,
  );
  if (!propertyContext) return [];

  const alias = propertyContext[1];
  const prefix = propertyContext[2] ?? "";
  const nodeAliases = new Map<string, string>();
  const nodePattern = /\(\s*([A-Za-z_][A-Za-z0-9_]*)\s*:\s*([A-Za-z_][A-Za-z0-9_]*)/g;
  for (const match of query.matchAll(nodePattern)) {
    nodeAliases.set(match[1], match[2]);
  }
  const typeName = nodeAliases.get(alias);
  let properties: string[];
  let detail: string;
  if (typeName) {
    properties = propertiesForType(typeName, ontologyByName);
    detail = `${typeName} property`;
  } else {
    const edgeAliases = new Map<string, string>();
    const edgePattern =
      /-\[\s*([A-Za-z_][A-Za-z0-9_]*)(?:\s*:\s*([A-Za-z_][A-Za-z0-9_]*))?/g;
    for (const match of query.matchAll(edgePattern)) {
      edgeAliases.set(match[1], match[2] ?? "");
    }
    if (!edgeAliases.has(alias)) return [];
    const edgeTypeName = edgeAliases.get(alias) ?? "";
    const edgeType = edgeTypes.find((type) => type.name === edgeTypeName);
    properties = edgeType?.properties ?? edgeProperties;
    detail = edgeTypeName
      ? `${edgeTypeName} relationship property`
      : "Relationship property";
  }

  const replaceStart = cursor - prefix.length;
  return properties
    .filter(
      (property) =>
        /^[A-Za-z_][A-Za-z0-9_]*$/.test(property) &&
        property.toLowerCase().startsWith(prefix.toLowerCase()),
    )
    .map((property) => ({
      value: property,
      detail,
      replaceStart,
      replaceEnd: cursor,
    }));
}

function ResultTable({ rows }: { rows: DisplayRow[] }) {
  const [page, setPage] = useState(0);
  const [rowsPerPage, setRowsPerPage] = useState(25);
  const columns = useMemo(
    () => Array.from(new Set(rows.flatMap((row) => Object.keys(row)))),
    [rows],
  );
  const visibleRows = rows.slice(page * rowsPerPage, page * rowsPerPage + rowsPerPage);

  useEffect(() => {
    setPage(0);
  }, [rows]);

  if (rows.length === 0) {
    return (
      <Box sx={{ py: 6, textAlign: "center" }}>
        <Typography color="text.secondary">No results to display.</Typography>
      </Box>
    );
  }

  return (
    <>
      <TableContainer sx={{ maxHeight: 460 }}>
        <Table size="small" stickyHeader>
          <TableHead>
            <TableRow>
              {columns.map((column) => (
                <TableCell key={column} sx={{ fontWeight: 700, whiteSpace: "nowrap" }}>
                  {column}
                </TableCell>
              ))}
            </TableRow>
          </TableHead>
          <TableBody>
            {visibleRows.map((row, index) => (
              <TableRow hover key={page * rowsPerPage + index}>
                {columns.map((column) => (
                  <TableCell
                    key={column}
                    sx={{
                      maxWidth: 420,
                      fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace",
                      fontSize: 12,
                      overflowWrap: "anywhere",
                    }}
                  >
                    {displayValue(row[column])}
                  </TableCell>
                ))}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </TableContainer>
      <TablePagination
        component="div"
        count={rows.length}
        page={page}
        rowsPerPage={rowsPerPage}
        rowsPerPageOptions={[10, 25, 50, 100]}
        onPageChange={(_, nextPage) => setPage(nextPage)}
        onRowsPerPageChange={(event) => {
          setRowsPerPage(Number(event.target.value));
          setPage(0);
        }}
      />
    </>
  );
}

function Metric({
  label,
  value,
}: {
  label: string;
  value: number | string;
}) {
  return (
    <Box
      sx={{
        minWidth: 96,
        px: 1.75,
        py: 1.25,
        border: "1px solid",
        borderColor: "divider",
        borderRadius: 2,
        bgcolor: "background.paper",
      }}
    >
      <Typography variant="h6" sx={{ fontWeight: 750, lineHeight: 1.2 }}>
        {value}
      </Typography>
      <Typography variant="caption" color="text.secondary">
        {label}
      </Typography>
    </Box>
  );
}

function PlanDetails({ plan }: { plan: ExplainPlan }) {
  return (
    <Stack spacing={2}>
      <Stack direction="row" spacing={1} useFlexGap flexWrap="wrap">
        <Chip color="primary" label={plan.strategy} />
        <Chip variant="outlined" label={`Access: ${plan.access_path}`} />
        <Chip variant="outlined" label={`Anchor: ${plan.anchor}`} />
        <Chip
          variant="outlined"
          label={`Estimated candidates: ${plan.estimated_candidates}`}
        />
      </Stack>
      <Typography color="text.secondary">{plan.reason}</Typography>
      <Divider />
      <Typography variant="subtitle2">Node estimates</Typography>
      <Stack direction="row" spacing={1} useFlexGap flexWrap="wrap">
        {plan.node_estimates.map((estimate) => (
          <Chip
            key={estimate.alias}
            size="small"
            label={`${estimate.alias}: ${estimate.estimated_candidates}`}
          />
        ))}
      </Stack>
      {plan.filters.length > 0 && (
        <>
          <Typography variant="subtitle2">Anchor filters</Typography>
          <Stack direction="row" spacing={1} useFlexGap flexWrap="wrap">
            {plan.filters.map((filter) => (
              <Chip key={filter} size="small" variant="outlined" label={filter} />
            ))}
          </Stack>
        </>
      )}
    </Stack>
  );
}

export default function App() {
  const [query, setQuery] = useState(initialQuery);
  const [apiToken, setApiToken] = useState("");
  const [cursorPosition, setCursorPosition] = useState(initialQuery.length);
  const [ontology, setOntology] = useState<OntologyType[]>([]);
  const [edgeTypes, setEdgeTypes] = useState<EdgeType[]>([]);
  const [edgeProperties, setEdgeProperties] = useState<string[]>([]);
  const [ontologyLoading, setOntologyLoading] = useState(true);
  const [ontologyError, setOntologyError] = useState("");
  const [editorFocused, setEditorFocused] = useState(false);
  const [completionDismissed, setCompletionDismissed] = useState(false);
  const [selectedCompletion, setSelectedCompletion] = useState(0);
  const [result, setResult] = useState<QueryResult | null>(null);
  const [resultQuery, setResultQuery] = useState("");
  const [plan, setPlan] = useState<ExplainPlan | null>(null);
  const [planQuery, setPlanQuery] = useState("");
  const [activeTab, setActiveTab] = useState(0);
  const [busy, setBusy] = useState<"run" | "explain" | null>(null);
  const [error, setError] = useState("");
  const editorRef = useRef<HTMLTextAreaElement | null>(null);
  const editorContainerRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    let active = true;
    setOntology([]);
    setEdgeTypes([]);
    setEdgeProperties([]);
    setOntologyError("");
    if (!apiToken.trim()) {
      setOntologyLoading(false);
      return () => {
        active = false;
      };
    }
    setOntologyLoading(true);
    fetch("/v1/ontology", {
      headers: { Authorization: `Bearer ${apiToken.trim()}` },
    })
      .then(async (response) => {
        if (!response.ok) {
          throw new Error(`Ontology request failed (${response.status})`);
        }
        const body = (await response.json()) as {
          types?: OntologyType[];
          edgeTypes?: EdgeType[];
          edgeProperties?: string[];
        };
        if (!Array.isArray(body.types)) {
          throw new Error("Ontology response did not contain a types array");
        }
        if (active) {
          const availableEdgeTypes = Array.isArray(body.edgeTypes) ? body.edgeTypes : [];
          setOntology(body.types);
          setEdgeTypes(availableEdgeTypes);
          setEdgeProperties(
            Array.isArray(body.edgeProperties)
              ? body.edgeProperties
              : availableEdgeTypes.flatMap((type) => type.properties ?? []),
          );
        }
      })
      .catch((requestError: unknown) => {
        if (active) {
          setOntologyError(
            requestError instanceof Error ? requestError.message : String(requestError),
          );
        }
      })
      .finally(() => {
        if (active) setOntologyLoading(false);
      });
    return () => {
      active = false;
    };
  }, [apiToken]);

  const completionSuggestions = useMemo(
    () =>
      getCompletionSuggestions(
        query,
        cursorPosition,
        ontology,
        edgeTypes,
        edgeProperties,
      ),
    [query, cursorPosition, ontology, edgeTypes, edgeProperties],
  );
  const completionsOpen =
    editorFocused && !completionDismissed && completionSuggestions.length > 0;

  useEffect(() => {
    setSelectedCompletion(0);
  }, [completionSuggestions]);

  function applyCompletion(suggestion: CompletionSuggestion) {
    const nextQuery =
      query.slice(0, suggestion.replaceStart) +
      suggestion.value +
      query.slice(suggestion.replaceEnd);
    const nextCursor = suggestion.replaceStart + suggestion.value.length;
    setQuery(nextQuery);
    setCursorPosition(nextCursor);
    setCompletionDismissed(false);
    requestAnimationFrame(() => {
      editorRef.current?.focus();
      editorRef.current?.setSelectionRange(nextCursor, nextCursor);
    });
  }

  function updateEditorCursor() {
    const cursor = editorRef.current?.selectionStart;
    if (cursor !== null && cursor !== undefined) {
      setCursorPosition(cursor);
    }
  }

  function handleEditorKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key === "Escape" && completionsOpen) {
      event.preventDefault();
      setCompletionDismissed(true);
      return;
    }
    if (!completionsOpen) return;
    if (event.key === "ArrowDown") {
      event.preventDefault();
      setSelectedCompletion((current) => (current + 1) % completionSuggestions.length);
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      setSelectedCompletion(
        (current) =>
          (current - 1 + completionSuggestions.length) % completionSuggestions.length,
      );
    } else if (event.key === "Tab" || event.key === "Enter") {
      event.preventDefault();
      applyCompletion(completionSuggestions[selectedCompletion]);
    }
  }

  async function submit(explain: boolean) {
    if (!query.trim() || !apiToken.trim() || busy) return;
    setBusy(explain ? "explain" : "run");
    setError("");
    try {
      if (explain) {
        setPlan(await postQuery<ExplainPlan>(query, apiToken.trim(), true));
        setPlanQuery(query);
      } else {
        setResult(await postQuery<QueryResult>(query, apiToken.trim(), false));
        setResultQuery(query);
        setActiveTab(0);
      }

    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : String(requestError));
    } finally {
      setBusy(null);
    }
  }

  async function openMetrics(event: MouseEvent<HTMLAnchorElement>) {
    event.preventDefault();
    const metricsWindow = window.open("about:blank", "_blank");
    if (!metricsWindow) {
      setError("The browser blocked the metrics window.");
      return;
    }
    metricsWindow.opener = null;
    try {
      const response = await fetch("/metrics", {
        headers: { Authorization: `Bearer ${apiToken.trim()}` },
      });
      if (!response.ok) {
        throw new Error(`Metrics request failed (${response.status})`);
      }
      const blob = new Blob([await response.text()], { type: "text/plain" });
      const url = URL.createObjectURL(blob);
      metricsWindow.location.replace(url);
      window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
    } catch (requestError) {
      metricsWindow.close();
      setError(requestError instanceof Error ? requestError.message : String(requestError));
    }
  }

  const resultViews = result
    ? [
        { label: `Rows (${result.rows.length})`, rows: result.rows },
        { label: `Nodes (${result.nodes.length})`, rows: result.nodes },
        { label: `Edges (${result.edges.length})`, rows: result.edges },
      ]
    : [];

  return (
    <Box sx={{ minHeight: "100vh", pb: 7 }}>
      <Box
        sx={{
          borderBottom: "1px solid",
          borderColor: "divider",
          bgcolor: "rgba(255,255,255,0.82)",
        }}
      >
        <Container maxWidth="xl">
          <Stack direction="row" alignItems="center" justifyContent="space-between" sx={{ py: 2 }}>
            <Stack direction="row" spacing={1.5} alignItems="center">
              <Box
                sx={{
                  display: "grid",
                  placeItems: "center",
                  width: 38,
                  height: 38,
                  borderRadius: 2,
                  color: "primary.main",
                  bgcolor: "rgba(67,92,232,0.1)",
                  fontWeight: 850,
                  letterSpacing: "-0.05em",
                }}
              >
                CQ
              </Box>
              <Box>
                <Typography variant="subtitle1" sx={{ fontWeight: 750, lineHeight: 1.2 }}>
                  Graph Explorer
                </Typography>
                <Typography variant="caption" color="text.secondary">
                  Query, inspect, and understand your graph
                </Typography>
              </Box>
            </Stack>
            <Tooltip title="Prometheus metrics">
              <Chip
                component="a"
                href="/metrics"
                clickable
                variant="outlined"
                label="Engine metrics"
                size="small"
                disabled={!apiToken.trim()}
                onClick={(event) => void openMetrics(event)}
              />
            </Tooltip>
          </Stack>
        </Container>
      </Box>

      <Container maxWidth="xl" sx={{ pt: { xs: 3, md: 5 } }}>
        <Stack spacing={3}>
          <Box>
            <Typography variant="h4" sx={{ fontWeight: 800, letterSpacing: "-0.04em" }}>
              Explore your data
            </Typography>
            <Typography color="text.secondary" sx={{ mt: 0.75 }}>
              Write a Cypher query, inspect matching records, or preview the planner&apos;s
              strategy before you run it.
            </Typography>
          </Box>

          {error && (
            <Alert severity="error" onClose={() => setError("")}>
              {error}
            </Alert>
          )}

          <Paper variant="outlined" sx={{ p: { xs: 2, md: 3 }, boxShadow: "0 10px 30px rgba(27,39,79,0.04)" }}>
            <Stack spacing={2}>
              <Stack direction="row" alignItems="center" justifyContent="space-between">
                <Typography variant="h6" sx={{ fontWeight: 750 }}>
                  Query editor
                </Typography>
                <Chip size="small" label="CYPHER" color="primary" variant="outlined" />
              </Stack>
              <Box ref={editorContainerRef}>
                <TextField
                  aria-label="Cypher query"
                  value={query}
                  inputRef={editorRef}
                  onChange={(event) => {
                    setQuery(event.target.value);
                    setCursorPosition(
                      event.target.selectionStart ?? event.target.value.length,
                    );
                    setCompletionDismissed(false);
                  }}
                  onClick={() => {
                    updateEditorCursor();
                    setCompletionDismissed(false);
                  }}
                  onSelect={updateEditorCursor}
                  onKeyUp={updateEditorCursor}
                  onKeyDown={handleEditorKeyDown}
                  onFocus={() => setEditorFocused(true)}
                  onBlur={() => setEditorFocused(false)}
                  multiline
                  minRows={5}
                  maxRows={14}
                  fullWidth
                  inputProps={{
                    "aria-autocomplete": "list",
                    "aria-expanded": completionsOpen,
                    "aria-controls": completionsOpen ? "cq-completion-list" : undefined,
                    "aria-activedescendant": completionsOpen
                      ? `cq-completion-${selectedCompletion}`
                      : undefined,
                  }}
                  placeholder="MATCH (person:Person)-[owns:OWNS]->(car:Car) RETURN person, owns, car"
                  helperText={
                    ontologyError
                      ? `Ontology hints unavailable: ${ontologyError}`
                      : ontologyLoading
                        ? "Loading ontology hints..."
                        : ontology.length > 0
                          ? `${ontology.length} ontology types and ${edgeTypes.length} relationship types loaded. Use : for types and . after an alias for properties.`
                          : "No ontology types are defined yet."
                  }
                  sx={{
                    "& .MuiOutlinedInput-root": {
                      alignItems: "flex-start",
                      bgcolor: "#fbfcff",
                      fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace",
                      fontSize: 14,
                      lineHeight: 1.7,
                    },
                  }}
                />
                <Popper
                  open={completionsOpen}
                  anchorEl={editorContainerRef.current}
                  placement="bottom-start"
                  sx={{ zIndex: 1300, width: editorContainerRef.current?.clientWidth }}
                >
                  <Paper
                    id="cq-completion-list"
                    role="listbox"
                    variant="outlined"
                    sx={{ maxHeight: 260, overflowY: "auto", mt: 0.5, boxShadow: 4 }}
                  >
                    {completionSuggestions.map((suggestion, index) => (
                      <MenuItem
                        key={`${suggestion.detail}-${suggestion.value}`}
                        id={`cq-completion-${index}`}
                        role="option"
                        aria-selected={index === selectedCompletion}
                        selected={index === selectedCompletion}
                        onMouseDown={(event) => event.preventDefault()}
                        onClick={() => applyCompletion(suggestion)}
                      >
                        <ListItemText
                          primary={suggestion.value}
                          secondary={suggestion.detail}
                          primaryTypographyProps={{ fontFamily: "ui-monospace, monospace" }}
                        />
                      </MenuItem>
                    ))}
                  </Paper>
                </Popper>
              </Box>
              <Stack
                direction={{ xs: "column", md: "row" }}
                spacing={1.5}
                alignItems={{ xs: "stretch", md: "center" }}
                justifyContent="space-between"
              >
                <TextField
                  label="API bearer token"
                  size="small"
                  type="password"
                  autoComplete="current-password"
                  value={apiToken}
                  onChange={(event) => setApiToken(event.target.value)}
                  placeholder="Enter a configured API token"
                  helperText="Used to authenticate API requests; authorization labels come from the token."
                  sx={{ minWidth: { md: 310 } }}
                />
                <Stack direction="row" spacing={1} justifyContent="flex-end">
                  <Button
                    variant="outlined"
                    onClick={() => void submit(true)}
                    disabled={!query.trim() || !apiToken.trim() || busy !== null}
                  >
                    {busy === "explain" && <CircularProgress size={16} sx={{ mr: 1 }} />}
                    Explain plan
                  </Button>
                  <Button
                    variant="contained"
                    onClick={() => void submit(false)}
                    disabled={!query.trim() || !apiToken.trim() || busy !== null}
                  >
                    {busy === "run" && <CircularProgress size={16} color="inherit" sx={{ mr: 1 }} />}
                    Run query
                  </Button>
                </Stack>
              </Stack>
            </Stack>
          </Paper>

          {plan && (
            <Paper variant="outlined" sx={{ p: { xs: 2, md: 3 } }}>
              <Stack spacing={2}>
                <Stack
                  direction={{ xs: "column", sm: "row" }}
                  alignItems={{ xs: "flex-start", sm: "center" }}
                  justifyContent="space-between"
                  spacing={1}
                >
                  <Typography variant="h6" sx={{ fontWeight: 750 }}>
                    Explain plan
                  </Typography>
                  <Chip size="small" variant="outlined" label="Preview - query not executed" />
                </Stack>
                <Typography
                  variant="body2"
                  color="text.secondary"
                  sx={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace" }}
                >
                  {planQuery}
                </Typography>
                <PlanDetails plan={plan} />
              </Stack>
            </Paper>
          )}

          {result && (
            <Paper variant="outlined" sx={{ p: { xs: 2, md: 3 } }}>
              <Stack spacing={2}>
                <Stack
                  direction={{ xs: "column", md: "row" }}
                  alignItems={{ xs: "flex-start", md: "center" }}
                  justifyContent="space-between"
                  spacing={1.5}
                >
                  <Box>
                    <Typography variant="h6" sx={{ fontWeight: 750 }}>
                      Query results
                    </Typography>
                    <Typography variant="caption" color="text.secondary">
                      {resultQuery}
                    </Typography>
                  </Box>
                  <Stack direction="row" spacing={1}>
                    <Metric label="Rows" value={result.rows.length} />
                    <Metric label="Nodes" value={result.nodes.length} />
                    <Metric label="Edges" value={result.edges.length} />
                  </Stack>
                </Stack>
                <Divider />
                <Tabs
                  value={activeTab}
                  onChange={(_, nextTab: number) => setActiveTab(nextTab)}
                  variant="scrollable"
                  scrollButtons="auto"
                >
                  {resultViews.map((view) => (
                    <Tab key={view.label} label={view.label} />
                  ))}
                </Tabs>
                <ResultTable rows={resultViews[activeTab]?.rows ?? []} />
              </Stack>
            </Paper>
          )}

          {!result && !plan && (
            <Paper
              variant="outlined"
              sx={{
                p: 4,
                textAlign: "center",
                borderStyle: "dashed",
                bgcolor: "rgba(255,255,255,0.68)",
              }}
            >
              <Typography variant="subtitle1" sx={{ fontWeight: 700 }}>
                Start with a query or preview its plan
              </Typography>
              <Typography variant="body2" color="text.secondary" sx={{ mt: 0.5 }}>
                Results and planner details will appear here.
              </Typography>
            </Paper>
          )}
        </Stack>
      </Container>
    </Box>
  );
}
