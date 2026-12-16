-- Tipo «appliance» (firewall/CGNAT, ex.: Hillstone). Equipamentos Hillstone já cadastrados passam para ele.
UPDATE devices SET kind = 'appliance', updated_at = now()
WHERE kind = 'outro' AND (name ILIKE '%hillstone%' OR vendor ILIKE '%hillstone%' OR last_hostname ILIKE 'CGN-%');
