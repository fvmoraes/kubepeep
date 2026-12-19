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
