/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { render, screen, within } from '@testing-library/react'
import { assert, expect, it } from 'vitest'

import { PublicModelCatalog } from '../components/public-model-catalog'

it('shows one card for a model with several precisions and lists a catalog-only model', () => {
  render(
    <PublicModelCatalog
      models={[
        { model_name: 'GLM-4.7-Flash', precisions: ['BF16', 'FP8', 'INT4'] },
        { model_name: 'Kimi-VL-A3B-Instruct', precisions: ['BF16'] },
      ]}
    />
  )

  expect(screen.getAllByRole('listitem')).toHaveLength(2)
  const glm = screen.getByRole('heading', { name: 'GLM-4.7-Flash' })
  const card = screen
    .getAllByRole('listitem')
    .find((item) => item.contains(glm))
  assert(card)
  for (const precision of ['BF16', 'FP8', 'INT4']) {
    expect(within(card).getByText(precision)).toBeVisible()
  }
  expect(
    screen.getByRole('heading', { name: 'Kimi-VL-A3B-Instruct' })
  ).toBeVisible()
  expect(screen.queryByRole('button')).not.toBeInTheDocument()
})
