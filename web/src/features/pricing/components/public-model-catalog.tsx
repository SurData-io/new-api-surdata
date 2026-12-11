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
import { useTranslation } from 'react-i18next'

import { PageTransition } from '@/components/page-transition'
import { Badge } from '@/components/ui/badge'
import { Card, CardHeader, CardTitle } from '@/components/ui/card'

import type { PublicModelCatalogEntry } from '../types'

export function PublicModelCatalog({
  models,
}: {
  models: PublicModelCatalogEntry[]
}) {
  const { t } = useTranslation()
  return (
    <PageTransition className='mx-auto w-full max-w-6xl px-4 pt-20 pb-10 sm:px-6'>
      <main>
        <h1 className='mb-8 text-center text-3xl font-bold tracking-tight sm:text-4xl'>
          {t('Model Square')}
        </h1>
        <ul className='grid gap-4 sm:grid-cols-2'>
          {models.map((model) => (
            <li key={model.model_name}>
              <Card>
                <CardHeader>
                  <CardTitle>
                    <h2>{model.model_name}</h2>
                  </CardTitle>
                  <div className='mt-2 flex flex-wrap gap-2'>
                    {model.precisions.map((precision) => (
                      <Badge key={precision} variant='secondary'>
                        {precision}
                      </Badge>
                    ))}
                  </div>
                </CardHeader>
              </Card>
            </li>
          ))}
        </ul>
      </main>
    </PageTransition>
  )
}
