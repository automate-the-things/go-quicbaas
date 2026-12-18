### Changed

- The cluster suite's `TestClusterTransactionCreateIfAbsent_TwoNodesOneWins`
  races a "key absent" transaction from clients on two nodes over 50 keys and
  checks that each key has exactly one winner, whose value every node serves
  and whose revision grows from round to round (#3744).
