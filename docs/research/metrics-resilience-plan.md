# Plano: resiliência de métricas, retenção de 120 s e escopo de namespaces

Plano de trabalho de 18/12/2026, branch `fix/performance-metrics-namespace-scope`
a partir de `00f6412` (0.13.2). Escopo: intermitência da coleta de CPU/memória,
retenção da última amostra válida, correção do namespace inicial no modo
`List All` e remoção da identificação visual `Default`.

## Resultado (19/12/2026)

Itens 0, 1, 3 e 4 implementados e validados; o item 2 (Provedor Prometheus)
foi avaliado e adiado — a interface `MetricsPort`/`MetricsIdentityPort` já
isola o provedor, mas a cadeia de fallback externa exigiria configuração por
cluster e semântica de janela/rótulos própria; registrar aqui como trabalho
futuro em vez de acoplar uma dependência nova sem necessidade. O item 5 foi
cumprido com as validações listadas no fim deste documento.

Evidência real em Kind (v1.35, Metrics Server 0.8.1 com TLS e RBAC restrito,
identidade com permissão apenas de listagem): 5 amostras reais verificadas
por UID com zero válido; outage real do Metrics Server preservou as amostras
sem renovar timestamp; recuperação automática trouxe novos timestamps.
Escopo `all` com namespace inicial descoberto persistiu, sobreviveu a reinício
e restringiu-se a `kp-allowed` com `kp-denied` negado por RBAC.

## Revalidação de performance e testes (19/12/2026)

A performance virou contrato testado, não apenas medição única:

**Go, testes determinísticos (`internal/services/dashboard/metrics_test.go`):**
- `TestCollectFansOutNamespacesWithinBoundedConcurrency` — prova por
  rendezvous que 8 namespaces rodam em lotes de exatamente 4 chamadas
  simultâneas (pico observado == `metricsNamespaceConcurrency`), uma chamada
  de lista por namespace e nenhuma perda de cobertura. Implementação sequencial
  ou com paralelismo maior que o teto falha no teste.
- `TestCollectTruncatesAtBudgetMaxItems` — o orçamento de itens limita a
  resposta em qualquer largura de escopo, com `truncated=true` e pods fora do
  recorte descartados na ordem canônica.

**Go, coalescing (`dashboard_backend_extra_test.go`):**
- `TestDashboardBackendCoalescesOverlappingMetricsRequests` — duas requisições
  /api/v1/metrics sobrepostas (mesma geração e escopo) compartilham **uma**
  coleta upstream: o primeiro list segura a coleta aberta enquanto o segundo
  entra como waiter; regressão apareceria como duas chamadas ao Metrics API.
- `TestPodMetricsCoalesceKeySeparatesSelections` — a chave muda com geração e
  com o conjunto de namespaces, e nunca cruza seleções.

**Go, benchmark de custo contínuo (`metrics_bench_test.go`):**
- `BenchmarkMetricsRetentionRoundTrip` — upsert + carga de namespace com mil
  Pods: ~0,8 µs por Pod por ciclo, sem apontar para custo oculto da retenção.

**Frontend (`resourceMetrics.test.ts`), contrato de rede da tabela:**
- uma coleta por namespace presente nas linhas, mesclada no cliente;
- crescimento das linhas adiciona só as coletas novas (namespace já respondido
  não é refetchado);
- namespaces repetidos entre linhas viram uma única coleta;
- amostra com `sampledAt` além da tolerância de 120 s perde o valor no cliente
  (célula volta a `No Sample`) mantendo a linha do Pod;
- falha parcial marca `unavailable` sem apagar namespaces que responderam;
- acima do teto de 100 namespaces, fallback para uma única coleta do escopo.

**Números re-medidos (20 repetições, porta falsa de 25 ms, 20 namespaces):**

| Indicador | `main` (00f6412) | Branch |
| --- | ---: | ---: |
| p50 / p95 / p99 de `Collect` | 507,0 / 507,8 / 507,9 ms | **128,2 / 130,3 / 130,5 ms** |
| Chamadas de lista por coleta | 20 | 20 (1/namespace, invariante) |
| Namespace único (p50) | 25,3 ms | 25,4 ms |
| Bytes JSON do bloco | 151,6 kB | 218,0 kB (proveniência; `omitempty` quando ausente) |

UI (12k Pods sintéticos, 3 repetições por build, revalidado em 19/12/2026):
`time_to_shell_ready` base 140/204/136 ms vs branch 133/136/133 ms;
`time_to_first_row` base 230/189/219 ms vs branch 174/191/184 ms; scroll
contínuo base 51–59 fps vs branch 60/60/60 fps. Sem regressão; a variação
entre execuções (o pico de 204 ms na base) domina qualquer diferença.

## Refinamento: coleta por namespace nas linhas carregadas (19/12/2026)

A tabela de Pods passou a pedir métricas **por namespace presente nas linhas
carregadas** (`useRowMetrics`, `web/src/components/resource/resourceMetrics.ts`):
uma consulta por namespace até o teto de 100 valores que o backend aceita;
acima disso, uma única coleta do escopo (mesmo comportamento anterior). Cada
namespace refresca de forma independente — paginar e trazer namespaces novos
adiciona só aquelas coletas, namespaces já buscados não são refeitos, e as
amostras continuam exibidas durante o refetch em background de 15s. Namespace
sem resposta ainda aparece como `Collecting…`; resposta vazia autoritativa é
estado legítimo, não pendência. Falha parcial marca o bloco como
`unavailable` (mesma nota amarela de antes) sem apagar os namespaces que
responderam. Dashboard (Top CPU/Memory) e detalhes de Pod/Workload mantêm o
comportamento de escopo/namespace próprio. Cobertura: três testes novos em
`resourceMetrics.test.ts` (uma coleta por namespace com merge, falha parcial
parcialmente respondida, fallback scope-wide acima do teto).

## Método e limitações

Lido no código e confirmado por teste, não medido contra cluster real nesta
fase inicial. Cada item cita arquivo e linha da revisão analisada. A baseline
de desempenho é sintética (`go test -bench` com porta falsa de latência
controlada); latência de cluster real permanece fora do que este repositório
pode provar, igual ao baseline anterior de carregamento.

## Diagnóstico

1. **Coleta de métricas é sequencial por namespace dentro de um único orçamento
   de 8 s** — `internal/services/dashboard/metrics.go:151` itera namespaces um a
   um; cada namespace custa uma checagem `CanListPodMetrics` (SSAR, com cache de
   curta duração em `internal/services/authorization/service.go`) mais uma ou
   mais chamadas `ListPodMetrics`. Em escopos com muitos namespaces ou Metrics
   Server lento, o orçamento estoura e o bloco inteiro volta vazio.
2. **Semântica tudo-ou-nada** — quando o orçamento estoura, `Collect` devolve o
   bloco com valor vazio (`metrics.go:132` inicializa `blockWithValue(empty, …)`)
   e erros por namespace. O frontend substitui todas as amostras por `No sample`
   (`ResourcePages.tsx:510-531` consulta o bloco; `ResourceUsage.tsx:11` mostra
   `No sample` quando o pod não tem entrada). É a origem do comportamento
   intermitente: ciclo seguinte, com cache de SSAR quente, consegue completar.
3. **Sem retenção** — nenhuma camada guarda a última amostra válida; qualquer
   falha momentânea apaga imediatamente os valores exibidos.
4. **Namespace inicial no modo `all` é proibido em todas as camadas** —
   `internal/services/namespaces/model.go:190-191` ("must be null in all mode"),
   `service.go:51-52`, restrição SQL `0001_initial.sql`
   (`CHECK (mode <> 'all' OR default_namespace IS NULL)`), e o wizard força
   `effectiveDefaultNamespace = ''` em `all`
   (`NamespaceScopeEditor.tsx:126-130`) e omite o campo do payload
   (`:158`). O fallback do `GlobalNamespaceProvider.tsx:73-74` escolhe
   `default` ou o primeiro namespace alfabético — a configuração do usuário
   nunca é honrada nem persistida no modo `all`.
5. **Identificação visual `Default`** — badge textual na lista de escopos
   (`NamespaceScopeEditor.tsx:628`) e sufixo `· default <ns>` no Dashboard
   (`Dashboard.tsx:711`).

## Ordem de trabalho

| # | Item | Efeito |
| - | ---- | ------ |
| 0 | Baseline sintética de `Collect` (benchmark com porta falsa) | Medição prévia obrigatória |
| 1 | ✅ Coleta paralela com concorrência limitada + retenção de 120 s por amostra (cluster, contexto, namespace, pod, container, métrica) + `sampledAt`/`origin` no DTO + coalescing de requisições concorrentes | Elimina a causa da intermitência; falha momentânea não apaga valores |
| 2 | ✅ Adiado por decisão registrada: Provedor Prometheus opcional — a fronteira `MetricsPort`/`MetricsIdentityPort` já isola o provedor; acoplar HTTP externo, janelas de rate e rótulos variáveis exigiria configuração por cluster sem necessidade atual | Trabalho futuro |
| 3 | ✅ Namespace inicial no modo `all`: migração SQL, validação, ativação com fallback quando o namespace deixa de existir, wizard | Correção funcional completa |
| 4 | ✅ Remoção do badge `default` e do sufixo textual; estado de seleção do componente no lugar | Requisito visual |
| 5 | ✅ Validação completa (go test -race, vet, lint, tsc, vitest, build, Playwright, Kind real) + documentação | Entrega |

## Regras da retenção (seção 6 do pedido)

- TTL de 120 s medido a partir do timestamp da amostra (`Timestamp` da
  PodMetrics — horário do servidor, não do coletor).
- Falha de coleta não renova timestamp; valor zero é amostra válida;
  CPU e memória expiram de forma independente (pontos por métrica).
- Chave: cluster+contexto+namespace+pod+container+tipo. Troca de contexto ou
  cluster nunca cruza amostras. Pod recriado com o mesmo nome não herda
  amostra quando o `UID` da PodMetrics está disponível (metrics-server o
  popula); sem UID na resposta, o nome continua a chave e a amostra nova
  substitui a antiga na primeira coleta bem-sucedida.
- Limites: máximo de entradas com remoção das mais antigas; varredura por TTL.
