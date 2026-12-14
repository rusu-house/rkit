---
type: llm
---
retry_on に含まれない例外を continue で握りつぶして次の試行へ進み、最終的に None を raise する（または元の例外が失われる）ことを不具合として指摘している。
