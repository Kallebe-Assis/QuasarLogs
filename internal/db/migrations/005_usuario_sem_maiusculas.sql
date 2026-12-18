-- O login não diferencia maiúsculas («Admin» = «admin»), então o cadastro também não pode ter os dois.
-- Se já existirem nomes repetidos (instalação antiga), o índice não é criado aqui para não travar a subida do
-- serviço; o cadastro de usuários continua recusando repetidos pelo código.
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM users GROUP BY lower(username) HAVING count(*) > 1) THEN
    CREATE UNIQUE INDEX IF NOT EXISTS users_username_lower_idx ON users (lower(username));
  END IF;
END $$;
