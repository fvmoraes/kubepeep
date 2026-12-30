# ADR 0007 — Catálogo de descoberta central e política de exclusão

- Status: aceito
- Data: 2026-12-29
- Escopo: descoberta de APIs, "Add Custom Resources", colunas de rede e exclusão
  individual e em lote.

## Contexto

1. **Descoberta lenta.** A descoberta varria cada group-version em separado:
   com 300 grupos de CRD eram 303 requisições, 28 s a 10 QPS. O cache anterior
   era por geração de seleção, então qualquer troca de escopo refazia a
   varredura, e a lista de recursos personalizados só abria depois dela.
2. **Exclusão dispersa.** Havia exclusão em lote apenas para ConfigMaps e
   Secrets, com regras próprias, e as rotas de exclusão individual aceitavam
   somente `confirmed: true` para qualquer tipo de objeto.

## Decisão

### Descoberta

- Um `DiscoveryStore` único (`internal/services/resources`) guarda o catálogo
  por **identidade do cluster** (hash de servidor, usuário, contexto e cluster),
  não por geração. Trocar de namespace ou escopo reaproveita o catálogo.
- Leitura *stale-while-revalidate*: a rota responde com o último catálogo
  válido sem esperar o cluster. O sync roda em segundo plano, com coalescência
  (uma sincronização por identidade), timeout de 60 s, backoff exponencial com
  jitter (15 s a 10 min) e preservação de grupos que falharam parcialmente.
- Descoberta agregada (`/api` e `/apis` com `application/json;g=apidiscovery.k8s.io;v=v2`
  ou `v2beta1`) em 2 requisições; servidores sem suporte caem para a varredura
  por group-version, que continua sendo o caminho mais lento.
- Persistência opcional em disco (`<cache>/discovery`), arquivos `0600` em
  diretório `0700`, escrita atômica, validação estrita de schema, idade máxima
  de 30 dias e no máximo 32 arquivos. Contém somente nomes públicos de APIs
  (group, version, resource, kind, shortNames, escopo). Nenhum token, kubeconfig
  ou conteúdo de objeto é gravado.
- O catálogo é ativado na troca de contexto (`SetActivationHook`) para estar
  quente antes de o usuário abrir a janela.
- A identidade de um recurso continua sendo o GVR; não há `RESTMapper`.
  Rejeitado: `DeferredDiscoveryRESTMapper` e `CachedDiscoveryInterface` do
  client-go, por não cancelarem via contexto e redescobrirem de forma síncrona
  em cache miss.

### Add Custom Resources

- A janela lê o catálogo local imediatamente, filtra no cliente (nome, Kind,
  alias, grupo, versão) e mostra a idade da última sincronização, com botão
  "Sync resources" (`refresh=true`).
- Registro manual por Group/Version/Resource, sem esperar a descoberta. Quando
  o catálogo conhece o recurso, ele define Kind, aliases e escopo.

### Exclusão

- Um serviço de exclusão único atende as rotas de lote e de objeto individual.
  O servidor **recalcula** o nível de risco; a interface apenas apresenta.
- **Nível 1 (padrão):** somente com evidência positiva: Pod ou ReplicaSet de um
  controlador vivo com o mesmo UID, kinds que o controlador recria (Endpoints só
  com Service que tenha seletor) e Events. Exige `confirmed: true`.
- **Nível 2 (reforçado):** todo o resto, incluindo Pods avulsos e de Jobs, kinds
  críticos (Deployments, StatefulSets, DaemonSets, CronJobs, Namespaces, PV/PVC,
  Services, Ingresses, Secrets, ConfigMaps, CRDs, RBAC, NetworkPolicies, Nodes,
  ServiceAccounts, quotas, entre outros) e **todos os custom resources**. Exige também `acknowledged: true` e
  `typedConfirmation == "DELETE"` exato, sem trim.
  Rejeitado: decidir pelo kind isoladamente; tratar GitOps/operators como
  garantia de recuperação.
- Cada item leva `uid` como precondição: um objeto recriado com o mesmo nome
  nunca é excluído. Cada item passa por `SelfSubjectAccessReview` próprio no
  momento da exclusão. A propagação é `Background` (padrão do kubectl; sem ela,
  Jobs `batch/v1` deixariam Pods órfãos).
- O KubePeep **nunca** remove finalizers, nunca define grace period e nunca usa
  `DeleteCollection`. Objetos presos por finalizer aparecem como `terminating`
  com a lista de finalizers.
- Operação assíncrona com polling (700 ms): até 500 itens por requisição, 4
  workers, 16 operações retidas por 30 min e 2 simultâneas. Cancelada ao mudar a
  geração ou ao encerrar o processo. Cada resultado é confirmado por leitura
  posterior: `deleted`, `terminating` ou `recreated`.
- A seleção cobre somente as linhas **carregadas**; a barra e o diálogo dizem
  isso explicitamente. Rejeitado: "selecionar todos os filtrados" no servidor,
  por não ter identidade (UID) confiável por item.

## Consequências

- Descoberta fria com 300 grupos: 303 requisições / 29,6 s → 2 requisições /
  8,4 ms (benchmark local com servidor simulado). Consulta quente: ~9 µs, 0
  requisições.
- As rotas individuais de exclusão agora podem responder `428
  CONFIRMATION_REQUIRED` para objetos de nível 2; clientes antigos que enviam só
  `confirmed: true` falham de forma explícita, sem excluir.
- Exclusão de objetos cluster-scoped pela interface usa a rota de lote (a rota
  individual exige namespace).

## Limites conhecidos

- Servidores sem descoberta agregada ainda varrem group-version a group-version.
- A identidade do cache não distingue contas diferentes que usam o mesmo plugin
  `exec` com os mesmos argumentos.
- O nível 1 depende de dados lidos no momento do preview; o servidor revalida no
  início, mas não depois, se um controlador sumir durante a operação.
- Seleção apenas de linhas carregadas; resultados em lote têm retenção em
  memória (30 min) e não sobrevivem a reinício.
- Sem indicador de frescor por lista; o catálogo de descoberta mostra a
  última sincronização e "may be out of date".
